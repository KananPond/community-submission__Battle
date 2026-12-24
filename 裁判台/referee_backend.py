#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""Firefight M7 · 裁判台后端（自检、上下半场对局编排、Glicko-2、三保险发布）。

对外暴露（由 referee_desk.py 转发并接 GUI）：
  · check_workspace(ws, ...)            选手包铺齐检查 + 源码编译 + arena check + 实跑 1 回合验证
  · contest_pipeline(...)               上下半场正式对局（全员收卷门控 + 单模型切片增量跑 + 冻结批次）
  · issue_half2_package / issue_half2_all  按已冻结上半场榜发下半场卷并分配自测积分
  · glicko2_update_period / series_outcome  R-7.7 与 R-1.5 纯 Python 参考实现

关键赛制保证：
  1. 「所有选手做完之前无法比赛」：当前半场任何一个已登记选手未收卷封存，正式 pipeline 直接拒绝。
  2. 「可单独给某一个模型只比上半场/只比下半场」：selected 只有 1 个模型时只补跑与该模型相关的标准对局；
     已跑过且哈希校验通过的冻结对局直接复用。分片跑完与一次全员跑的对局集合、S 分数严格一致。
  3. 三保险：SQLite + 原始 JSON 文件 + SHA-256（manifest / 个人冻结分数 / bot 快照树哈希 / 积分账本链）。
"""

from __future__ import annotations

import json
import math
import os
import shutil
import subprocess
import sys
import tempfile
import time
import uuid
from pathlib import Path
from typing import Any, Callable

APP_DIR = Path(__file__).resolve().parent
if str(APP_DIR) not in sys.path:
    sys.path.insert(0, str(APP_DIR))

import tournament_store as tstore  # noqa: E402
import arena_platform as platform_mod  # noqa: E402
import importlib.util  # noqa: E402

_spec = importlib.util.spec_from_file_location("ff_service_backend", APP_DIR / "赛务.py")
service = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(service)

MATCH_RECORD_DIR = "match-records"
TEST_RECORD_DIR = Path("tests") / "test-results"
NON_CONTESTANT_DIRS = {"match-records", "tests", "_contestants"}


class PipelineError(Exception):
    pass


def _emit_line(emit, text: str, tag: str = "") -> None:
    if emit is not None:
        emit(("line", str(text), tag))
    else:
        print(text, flush=True)


def _emit_exit(emit, code: int, msg=None) -> None:
    if emit is not None:
        emit(("exit", int(code), msg))


def default_record_base(root: Path, scope: str) -> Path:
    return Path(root) / (MATCH_RECORD_DIR if scope == "official" else TEST_RECORD_DIR)


# ---------------------------------------------------------------- 进程树终止与 arena 纯 CLI 单局
def kill_proc_tree(proc: subprocess.Popen) -> None:
    if proc is None or proc.poll() is not None:
        return
    try:
        if os.name == "nt":
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(proc.pid)],
                           capture_output=True, timeout=15)
        else:
            import signal
            os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
    except Exception:  # noqa: BLE001
        try:
            proc.kill()
        except Exception:  # noqa: BLE001
            pass


def run_official_leg(spec: dict, ctx: dict) -> dict:
    """正式比赛的一局：通过 arena 纯 CLI（`arena run --result-json --record`）跑，不拉任何 WebUI。"""
    proc_box = ctx.get("proc_box") or {}
    cancel = ctx.get("cancel") or {}
    log_path = Path(ctx["log_path"])
    log_path.parent.mkdir(parents=True, exist_ok=True)
    arena_bin = str(ctx["arena_bin"])
    engine_dir = str(ctx["engine_dir"])
    argv = [arena_bin, "run", "--map", spec["map_id"], "--map-dir", str(ctx["maps_dir"]),
            "--seed", str(int(spec["seed"])), "--turns", str(int(spec["turns"])),
            "--blue", spec.get("blue_country", "CN"), "--red", spec.get("red_country", "RU"),
            "--blue-name", spec["blue"], "--red-name", spec["red"],
            "--record", spec["replay_json"], "--result-json", spec["result_json"]]
    if spec.get("blue_bot"):
        argv += ["--bot-blue", spec["blue_bot"]]
        if spec.get("blue_level"):
            argv += ["--blue-level", spec["blue_level"]]
        if spec.get("blue_orbat"):
            argv += ["--orbat-blue", spec["blue_orbat"]]
        if spec.get("blue_deployment"):
            argv += ["--deployment-blue", spec["blue_deployment"]]
    else:
        argv += ["--blue-level", spec.get("blue_level") or "medium"]
    if spec.get("red_bot"):
        argv += ["--bot-red", spec["red_bot"]]
        if spec.get("red_level"):
            argv += ["--red-level", spec["red_level"]]
        if spec.get("red_orbat"):
            argv += ["--orbat-red", spec["red_orbat"]]
        if spec.get("red_deployment"):
            argv += ["--deployment-red", spec["red_deployment"]]
    else:
        argv += ["--red-level", spec.get("red_level") or "medium"]

    timeout_s = float(ctx.get("game_timeout_seconds") or 1800)
    start = time.time()
    with open(log_path, "w", encoding="utf-8") as lf:
        lf.write("COMMAND: " + " ".join(argv) + "\n\n")
        lf.flush()
        try:
            proc = subprocess.Popen(argv, cwd=engine_dir, stdout=lf, stderr=subprocess.STDOUT)
        except OSError as e:
            return {"ok": False, "error": "无法启动 arena 进程：%s" % e}
        proc_box["proc"] = proc
        cancelled = False
        timed_out = False
        while proc.poll() is None:
            if cancel.get("cancelled"):
                cancelled = True
                kill_proc_tree(proc)
                break
            if time.time() - start > timeout_s:
                timed_out = True
                kill_proc_tree(proc)
                break
            time.sleep(0.2)
        code = proc.wait()
        proc_box.pop("proc", None)
    if cancelled:
        return {"ok": False, "cancelled": True, "error": "用户中止"}
    if timed_out:
        return {"ok": False, "error": "对局超时（%ds）已终止，日志 %s" % (int(timeout_s), log_path)}
    if code != 0 or not Path(spec["result_json"]).is_file():
        try:
            tail = log_path.read_text(encoding="utf-8", errors="replace")[-1500:]
        except OSError:
            tail = ""
        return {"ok": False, "error": "arena run 退出码 %s：%s" % (code, tail)}
    try:
        mr = tstore.read_json(spec["result_json"])
        # 基本校验：结果中的参赛身份与请求一致
        if mr.get("blue") != spec["blue"] or mr.get("red") != spec["red"]:
            return {"ok": False, "error": "result-json 的 blue/red 与请求不一致：%s" % mr}
    except Exception as e:  # noqa: BLE001
        return {"ok": False, "error": "result-json 解析失败：%s" % e}
    return {"ok": True, "result": mr, "log_path": str(log_path)}


# ---------------------------------------------------------------- 冻结快照登记
def snapshot_and_register_freeze(store: tstore.Store, cid: str, ws: Path, half: int) -> dict:
    info = service.half_freeze_info(ws, half)
    if not info:
        raise PipelineError("模型 %s 在第 %d 半场尚未收卷封存" % (cid, half))
    src_code = Path(info["code_dir"])
    tsha = info["tree_sha256"]
    snap_root = store.record_base / "frozen-bots" / ("half%d" % half) / cid / tsha[:24]
    snap_root.mkdir(parents=True, exist_ok=True)
    if not (snap_root / "manifest.json").is_file():
        tmp = snap_root.with_name(snap_root.name + ".tmp-%s" % uuid.uuid4().hex[:6])
        if tmp.exists():
            shutil.rmtree(tmp)
        shutil.copytree(src_code, tmp)
        files = {}
        for p in sorted(tmp.rglob("*")):
            if p.is_file():
                files[p.relative_to(tmp).as_posix()] = {"sha256": tstore.sha256_file(p), "bytes": p.stat().st_size}
        m_sha = tstore.digest_obj(files)
        tstore.write_json_atomic(tmp / "manifest.json", {"files": files, "manifest_sha256": m_sha})
        if snap_root.exists():
            shutil.rmtree(snap_root)
        os.rename(tmp, snap_root)
    actual_tree = tstore.tree_digest(snap_root)
    if actual_tree != tsha:
        raise PipelineError("冻结快照树哈希与收卷记录不符（%s 第 %d 半场）：期望 %s 实得 %s" % (
            cid, half, tsha[:16], actual_tree[:16]))
    mf = snap_root / "manifest.json"
    m_sha = tstore.sha256_file(mf) if mf.is_file() else ""
    store.record_freeze(cid, half, tsha, info.get("orbat_sha256"), info.get("country") or "CN",
                        snap_root, m_sha, float(info.get("used_minutes", 0.0)), set_active=True)
    return {"contestant": cid, "half": half, "tree_sha256": tsha, "snapshot_dir": str(snap_root),
            "orbat": str(snap_root / "orbat.json") if (snap_root / "orbat.json").is_file() else None,
            "country": info.get("country") or "CN", "used_minutes": info.get("used_minutes", 0.0)}


# ---------------------------------------------------------------- 工作区自检
def check_workspace(ws: Path, mode: str = "", go_exe=None, go_from="") -> tuple[list[tuple[str, str]], bool]:
    ws = Path(ws)
    lines: list[tuple[str, str]] = []
    go_exe = go_exe or (platform_mod.find_go_exe(None))
    try:
        chk0 = service.check_package(ws)
        if not chk0["issued"]:
            got = service.issue(ws, half=1)
            lines.append(("已自动补齐选手包：%s" % "、".join(got[:6]), "ok"))
    except Exception as e:  # noqa: BLE001
        lines.append(("铺选手包失败：%s" % e, "err"))
        return lines, False

    chk = service.check_package(ws)
    lines.append(("工作区：%s（规则 %s，引擎规则 %s）" % (ws, mode or service.rules_version(), service.rules_version()), "dim"))
    if not chk["ready"]:
        lines.append(("选手包不齐：缺 %s，交付入口 %s" % ("、".join(chk["missing"]), chk["submission"]), "err"))
        return lines, False
    lines.append(("选手包齐备 · 入口 %s%s" % (chk["submission"], " · 当前仍是模板未修改" if chk["is_template"] else ""), "ok"))
    if chk["is_template"]:
        lines.append(("  提示：交付源码与模板逐字节相同，比赛可跑但可能还没写出策略。", "dim"))

    src, _ = service.main_source_dir(ws)
    orbat = service.find_orbat_file(ws, src)
    go_from = go_from or "go"

    with tempfile.TemporaryDirectory(prefix="ff-selfcheck-") as td:
        tmp = Path(td)
        # 1. 编译 bot
        try:
            tsha = tstore.tree_digest(src)
            exe = platform_mod.compile_bot_exe(src, tsha, tmp / "bot-cache", service.ENGINE, go_exe)
            lines.append(("go build bot 通过：%s（SHA-256 %s…）" % (exe.name, tsha[:12]), "ok"))
        except Exception as e:  # noqa: BLE001
            lines.append(("bot 编译失败：%s" % e, "err"))
            return lines, False

        # 2. 编译选手包内 arena 并跑 arena check
        arena_dir = service.pkg_dir(ws) / "arena"
        arena_exe = tmp / ("arena.exe" if os.name == "nt" else "arena")
        try:
            p = subprocess.run([go_exe, "build", "-o", str(arena_exe), "./cmd/arena"],
                               cwd=str(arena_dir), capture_output=True, text=True,
                               encoding="utf-8", errors="replace", timeout=120)
            if p.returncode != 0:
                lines.append(("arena 副本编译失败：%s" % (p.stderr or p.stdout)[-1200:], "err"))
                return lines, False
            lines.append(("arena 副本编译通过（go %s）" % Path(go_exe).name, "ok"))
            pc = subprocess.run([str(arena_exe), "check"], cwd=str(arena_dir), capture_output=True,
                                text=True, encoding="utf-8", errors="replace", timeout=120)
            if pc.returncode != 0:
                lines.append(("arena check 自检失败：%s" % (pc.stdout + pc.stderr)[-1500:], "err"))
                return lines, False
            lines.append(("arena check 通过（装备目录 + 地图 + 协议往返 + 三回合）", "ok"))
        except Exception as e:  # noqa: BLE001
            lines.append(("arena 构建/自检异常：%s" % e, "err"))
            return lines, False

        # 3. 用选手 bot 实跑 2 回合 + 生成回放并用回放器加载复核
        rec = tmp / "selfcheck-replay.json"
        run_cmd = [str(arena_exe), "run", "--map-dir", str(arena_dir / "Maps"), "--map", "d01-demerthin",
                   "--turns", "2", "--bot-blue", str(exe), "--record", str(rec)]
        if orbat:
            run_cmd += ["--orbat-blue", str(orbat)]
        try:
            pr = subprocess.run(run_cmd, cwd=str(arena_dir), capture_output=True, text=True,
                                encoding="utf-8", errors="replace", timeout=120)
            if pr.returncode != 0 or not rec.is_file():
                lines.append(("bot 实跑 2 回合失败：%s" % (pr.stderr or pr.stdout)[-1500:], "err"))
                return lines, False
            pv = subprocess.run([str(arena_exe), "replay", "--in", str(rec), "--no-html", "--verify"],
                                cwd=str(arena_dir), capture_output=True, text=True,
                                encoding="utf-8", errors="replace", timeout=120)
            if pv.returncode != 0:
                lines.append(("回放器确定性复核失败：%s" % (pv.stderr or pv.stdout)[-1000:], "err"))
                return lines, False
            lines.append(("实跑 + 回放器 verify 通过（协议与确定性都没问题）", "ok"))
        except Exception as e:  # noqa: BLE001
            lines.append(("实跑验证异常：%s" % e, "err"))
            return lines, False

    lines.append(("结论：自检全部通过，可以开始计时编码。", "ok"))
    return lines, True


# ---------------------------------------------------------------- 正式对局编排
def _sha_for_participant(pid: str, active_sha: dict[str, str]) -> str:
    if pid.startswith("baseline@"):
        return "baseline:" + pid.split("@", 1)[1]
    return active_sha[pid]


def _participant_arena_params(pid: str, info_map: dict, side: str) -> dict:
    p = info_map[pid]
    out = {f"{side}_country": p.get("country") or ("RU" if side == "red" else "CN")}
    if p.get("bot_exe"):
        out[f"{side}_bot"] = p["bot_exe"]
        out[f"{side}_level"] = p.get("level") or "medium"
        out[f"{side}_orbat"] = p.get("orbat")
    else:
        out[f"{side}_bot"] = None
        out[f"{side}_level"] = p.get("level") or "medium"
    return out


def _is_complete_series(expected_keys_for_contestant: set[str], present_keys: set[str]) -> bool:
    return expected_keys_for_contestant.issubset(present_keys)


def _expected_keys_per_model(half_cfg: dict) -> dict[str, set[str]]:
    model_set = {p for p in half_cfg["participants"] if not p.startswith("baseline@")}
    half = int(half_cfg["half"])
    # 预先查不到具体 active sha 时，用与模型关联的期望局数衡量完整性更稳：
    # 但精确 key 需要 sha，这里按逻辑对阵键（map,seed,blue,red,turns）统计。
    out: dict[str, set[str]] = {m: set() for m in model_set}
    for leg in tstore.expected_schedule(half_cfg):
        b, r = leg["blue"], leg["red"]
        if b not in model_set and r not in model_set:
            continue  # 基准互打不进正式榜
        logical = "%s|%s|%d|%s|%s" % (leg["map_id"], leg["turns"], leg["seed"], b, r)
        if b in out:
            out[b].add(logical)
        if r in out:
            out[r].add(logical)
    return out


def _logical_key(row: dict) -> str:
    return "%s|%s|%d|%s|%s" % (row["map_id"], int(row["turns"]), int(row["seed"]), row["blue"], row["red"])


def compute_half_view(store: tstore.Store, half: int, half_cfg: dict,
                      weights: tuple[float, float] = (0.8, 0.2)) -> tuple[dict[str, dict], dict[str, set[str]], bool]:
    recs = []
    for m in store.active_matches(half, half_cfg["maps"], half_cfg["turns"]):
        if m["blue"] not in half_cfg["participants"] or m["red"] not in half_cfg["participants"]:
            continue
        recs.append(store.match_row_to_record(m))
    stats = tstore.half_scores_from_records(recs, half_cfg["participants"])
    model_set = {p for p in half_cfg["participants"] if not p.startswith("baseline@")}
    exp_by_model = _expected_keys_per_model(half_cfg)
    all_complete = True
    for m in sorted(model_set):
        expected_legs = len(exp_by_model[m])
        complete = expected_legs > 0 and stats[m]["legs_used"] == expected_legs
        stats[m]["complete"] = complete
        stats[m]["expected_series"] = expected_legs // 2
        stats[m]["expected_legs"] = expected_legs
        all_complete = all_complete and complete
    all_complete = all_complete and bool(model_set)

    # 若为下半场且已有上半场榜/S1，计算进步指数与加权总分
    if int(half) == 2:
        h1_cfg = store.get_half_config(1)
        s1_map = {}
        if h1_cfg:
            rec1 = [store.match_row_to_record(m) for m in store.active_matches(1, h1_cfg["maps"], h1_cfg["turns"])]
            st1 = tstore.half_scores_from_records(rec1, h1_cfg["participants"])
            s1_map = {k: v.get("s") for k, v in st1.items()}
        for m, st in stats.items():
            s1 = s1_map.get(m)
            st["s_up"] = s1
            if s1 is not None and st.get("s") is not None:
                st.update(tstore.compute_total_score(float(s1), float(st["s"]), weights[0], weights[1]))
    return stats, exp_by_model, all_complete


def publish_half_standings(store: tstore.Store, half: int, stats: dict[str, dict], frozen: bool,
                           source: str, weights: tuple[float, float]) -> list[dict]:
    model_stats = {k: v for k, v in stats.items() if not k.startswith("baseline@")}
    if int(half) == 2 and all(v.get("total") is not None for v in model_stats.values()) and model_stats:
        rows = sorted(model_stats.values(), key=lambda r: (-r["total"], -(r["s"] or 0), r["contestant"]))
        s_sorted = sorted(model_stats.values(), key=lambda r: (-(r["s"] or 0), r["contestant"]))
        s_ranks = {r["contestant"]: i + 1 for i, r in enumerate(s_sorted)}
        prev, rank = None, 0
        for i, r in enumerate(rows, 1):
            key = (r["total"], r["s"])
            if key != prev:
                rank = i
                prev = key
            r["rank"] = rank
            r["rank_by_s2"] = s_ranks[r["contestant"]]
    else:
        rows = tstore.rank_half_scores(model_stats)
    store.publish_standings(half, rows, frozen, source)
    # 写出可直接查看的 JSON / Markdown 榜
    suffix = "half1-standings" if half == 1 else "half2-final-standings"
    tstore.write_json_atomic(store.record_base / (suffix + ".json"),
                             {"half": half, "frozen": bool(frozen), "weights": list(weights),
                              "rows": rows, "published_at": time.time()})
    md = format_standings_md(half, rows, frozen, weights)
    (store.record_base / (suffix + ".md")).write_text(md, encoding="utf-8")
    return rows


def format_standings_md(half: int, rows: list[dict], frozen: bool, weights) -> str:
    title = "上半场排名（用于发下半场自测积分）" if half == 1 else "下半场与最终加权总分榜"
    lines = ["# %s" % title, "",
             "- 状态：%s（%s）" % ("正式冻结" if frozen else "进行中快照（尚未覆盖全部赛程）",
                                    time.strftime("%Y-%m-%d %H:%M:%S")), ""]
    if half == 1:
        lines += ["半场得分 S = 小系列场均分（同图换边两局为一个小系列，按 R-1.5 定胜负：胜 1 / 平 0.5 / 负 0，取平均）。",
                  "", "| 排名 | 模型 | 上半场 S | 胜/平/负系列 | 完整 |", "|---:|---|---:|---|---|"]
        for r in rows:
            lines.append("| %d | %s | %s | %s/%s/%s | %s |" % (
                r["rank"], r["contestant"], "%.4f" % (r["s"] or 0), r["wins"], r["draws"], r["losses"],
                "是" if r.get("complete") else "否"))
        w = weights
        lines += ["", "> 下半场总分规则：D = S下 − S上；总分 = %.2f × S下 + %.2f × D。" % (w[0], w[1])]
    else:
        w = weights
        lines += ["总分公式：`D = S下 − S上`，`总分 = %.2f × S下 + %.2f × D`。" % (w[0], w[1]), "",
                  "| 总排名 | 模型 | 上半场 S上 | 下半场 S下 | 进步指数 D | 总分 | 下半场S名次 | 完整 |",
                  "|---:|---|---:|---:|---:|---:|---:|---|"]
        for r in rows:
            lines.append("| %s | %s | %s | %s | %s | %s | %s | %s |" % (
                r["rank"], r["contestant"],
                "%.4f" % r["s_up"] if r.get("s_up") is not None else "—",
                "%.4f" % r["s"] if r.get("s") is not None else "—",
                "%+.4f" % r["delta"] if r.get("delta") is not None else "—",
                "%.4f" % r["total"] if r.get("total") is not None else "—",
                r.get("rank_by_s2", "—"), "是" if r.get("complete") else "否"))
    return "\n".join(lines) + "\n"


def contest_pipeline(picked, maps_count: int = 1, mode: str = "", scope: str = "official",
                     *, root=None, record_base=None, emit=None, go_exe=None, go_from=None,
                     proc_box=None, cancel=None, half: int = 1, turns: int | None = None,
                     weights: tuple[float, float] | None = None,
                     runner: Callable[[dict, dict], dict] | None = None,
                     map_ids: list[str] | None = None,
                     include_baselines: bool | None = None,
                     render_batch_html: bool = False,
                     bot_builder: Callable | None = None,
                     arena_builder: Callable | None = None) -> Path | None:
    contest_pipeline.last_exit_code = 1
    cancel = cancel if cancel is not None else {}
    half = int(half or 1)
    try:
        if half not in (1, 2):
            raise PipelineError("半场参数 half 只能是 1 或 2，收到 %r" % half)
        if not picked:
            raise PipelineError("未指定要跑的选手（picked 为空）")
        first_ws = Path(picked[0][0])
        root = Path(root) if root is not None else first_ws.parent.resolve()
        record_base = Path(record_base) if record_base is not None else default_record_base(root, scope)
        store = tstore.Store(record_base)
        m7 = service.m7_config()
        weights = tuple(weights or (m7["score_weights"]["w1"], m7["score_weights"]["w2"]))
        go_exe = go_exe or platform_mod.find_go_exe(None)

        def say(t, tag=""):
            _emit_line(emit, t, tag)

        say("— M7 第 %s 场（%s）正式对局开始 —" % ("上半" if half == 1 else "下半", "测试" if scope != "official" else "正式"), "dim")
        say("  比赛根目录：%s" % root, "dim")

        # 1. 同步比赛根目录下所有工作区为登记选手
        discovered = _scan_contestants(root)
        reg_entries = [(cid, ws, cid) for cid, ws in discovered.items()]
        store.register_contestants(reg_entries)
        db_conts = {r["id"]: Path(r["ws_path"]) for r in store.contestants()}
        for cid, ws in discovered.items():
            db_conts[cid] = ws
        all_model_ids = sorted(db_conts.keys())

        selected_ids = []
        for p in picked:
            cid = Path(p[0]).name
            if cid not in selected_ids:
                selected_ids.append(cid)
        unknown = [c for c in selected_ids if c not in db_conts]
        if unknown:
            raise PipelineError("选中模型不在比赛根目录 %s 的选手工作区中：%s" % (root, unknown))

        # 2. 全员收卷门控（用户确认口径：在所有选手做完之前无法进行比赛）
        not_done = []
        for cid in all_model_ids:
            info = service.half_freeze_info(db_conts[cid], half)
            if not info or not info.get("code_dir") or not Path(info["code_dir"]).is_dir():
                not_done.append(cid)
        if not_done:
            msg = ("第 %d 半场拒绝开赛：以下 %d 个已登记选手尚未完成该半场收卷封存（做完）：\n  %s\n"
                   "规则：所有选手都做完并收卷后才能比赛。收卷后可在比赛列表只勾选 1 个模型，只跑它的该半场切片。"
                   % (half, len(not_done), "、".join(not_done)))
            for ln in msg.splitlines():
                say(ln, "err")
            raise PipelineError(msg)

        # 3. 冻结快照登记 + 预编译所有涉及的 bot（编译不过直接整批失败，绝不跑一半）
        active_freezes = {}
        for cid in all_model_ids:
            info = snapshot_and_register_freeze(store, cid, db_conts[cid], half)
            active_freezes[cid] = info
        active_sha = {cid: info["tree_sha256"] for cid, info in active_freezes.items()}
        cache_root = store.record_base / "official-cache" / "bots"
        info_map: dict[str, dict] = {}
        bot_builder = bot_builder or platform_mod.compile_bot_exe
        say("正在预编译并核验 %d 个已冻结 bot…" % len(all_model_ids), "dim")
        for cid, info in active_freezes.items():
            exe = bot_builder(Path(info["snapshot_dir"]), info["tree_sha256"],
                              cache_root, service.ENGINE, go_exe)
            info_map[cid] = {"tree_sha256": info["tree_sha256"], "bot_exe": str(exe),
                             "orbat": info["orbat"], "country": info["country"], "level": None,
                             "deployment": (str(Path(info["snapshot_dir"]) / "deployment.json")
                                            if (Path(info["snapshot_dir"]) / "deployment.json").is_file() else None)}

        use_baselines = (len(all_model_ids) == 1) if include_baselines is None else bool(include_baselines)
        if len(all_model_ids) == 1 and not use_baselines:
            use_baselines = True  # 单人榜必须有对手才能产出 S
        baselines = ["baseline@medium", "baseline@strong"] if use_baselines else []
        for bid in baselines:
            lvl = bid.split("@", 1)[1]
            info_map[bid] = {"tree_sha256": "baseline:" + lvl, "bot_exe": None, "level": lvl,
                             "orbat": None, "country": "RU"}
        for b in baselines:
            active_sha[b] = info_map[b]["tree_sha256"]

        # 4. 锁定半场标准赛程（图池、单局回合数、参赛名单、种子）
        comp_pool = _competition_maps_full()
        maps = list(map_ids) if map_ids else comp_pool[:max(1, int(maps_count))]
        if not maps:
            raise PipelineError("图池为空")
        official_turns = int(turns or m7["official_turns"])
        half_cfg = {
            "half": half, "maps": maps, "turns": official_turns,
            "participants": sorted(all_model_ids + baselines),
            "base_seed": int(m7["base_seed"]), "scope": scope,
        }
        try:
            locked = store.lock_half_config(half, half_cfg)
        except ValueError as e:
            raise PipelineError(str(e))
        half_cfg = locked

        # 5. 计算切片增量赛程
        expected_all = [leg for leg in tstore.expected_schedule(half_cfg)
                        if leg["blue"] in all_model_ids or leg["red"] in all_model_ids]
        relevant = [leg for leg in expected_all
                    if leg["blue"] in selected_ids or leg["red"] in selected_ids]
        rel_keys = [tstore.leg_unique_key(half, leg, active_sha[leg["blue"]], active_sha[leg["red"]]) for leg in relevant]
        existing_rows = store.match_rows_for_keys(rel_keys)
        verified_existing: dict[str, dict] = {}
        for row in existing_rows:
            # 复用前必须先过文件哈希检查，坏档绝不静默重打或掩盖
            if not Path(row["result_path"]).is_file() or not Path(row["replay_path"]).is_file():
                raise PipelineError("已冻结对局的原始 JSON 缺失：%s" % row["match_key"])
            if (tstore.sha256_file(row["result_path"]) != row["result_sha256"]
                    or tstore.sha256_file(row["replay_path"]) != row["replay_sha256"]):
                raise PipelineError("已冻结对局文件 SHA-256 校验失败（疑似被篡改）：%s" % row["match_key"])
            verified_existing[row["match_key"]] = row

        to_run = []
        for leg, key in zip(relevant, rel_keys):
            if key not in verified_existing:
                to_run.append((leg, key))

        reused_for_slice = len(relevant) - len(to_run)
        say("  全半场应跑 %d 局；本次选中模型：%s（半场 %d，单局 %d 回合，图 %s）" % (
            len(expected_all), "、".join(selected_ids), half, official_turns, "、".join(maps)), "dim")
        say("  切片相关 %d 局：已冻结可直接复用 %d 局，本次需新增 %d 局。" % (
            len(relevant), reused_for_slice, len(to_run)), "dim")

        batch_id = time.strftime("%m%d-%H%M%S") + "-h%d-%s" % (half, uuid.uuid4().hex[:5])
        batch_dir = Path(record_base) / batch_id
        for sub in ("matches", "replays", "logs", "scores", "deployments"):
            (batch_dir / sub).mkdir(parents=True, exist_ok=True)
        tstore.write_json_atomic(batch_dir / "config.json", {
            "batch_id": batch_id, "half": half, "scope": scope, "targets": selected_ids,
            "half_config": half_cfg, "weights": list(weights), "reused_planned": reused_for_slice,
            "planned_new_matches": len(to_run), "started_at": time.time(),
            "bot_tree_sha256": active_sha, "mode": mode,
        })

        if arena_builder is not None:
            arena_bin = arena_builder()
        else:
            arena_bin = platform_mod.ensure_arena_bin(service.ENGINE, store.record_base, go_exe)
        run_fn = runner or run_official_leg
        new_done = 0
        cancelled_flag = False
        batch_errors = []
        ctx_base = {"arena_bin": str(arena_bin), "engine_dir": str(service.ENGINE),
                    "maps_dir": str(service.ENGINE / "Maps"), "go_exe": go_exe,
                    "proc_box": proc_box if proc_box is not None else {}, "cancel": cancel}

        for leg, key in to_run:
            if cancel.get("cancelled"):
                cancelled_flag = True
                break
            pid_blue, pid_red = leg["blue"], leg["red"]
            safe = "".join(ch if ch.isalnum() or ch in ("-", "_", "@") else "_" for ch in key)
            spec = {"map_id": leg["map_id"], "seed": int(leg["seed"]), "turns": int(leg["turns"]),
                    "blue": pid_blue, "red": pid_red,
                    "result_json": str(batch_dir / "matches" / (safe + ".json")),
                    "replay_json": str(batch_dir / "replays" / (safe + ".json"))}
            spec.update(_participant_arena_params(pid_blue, info_map, "blue"))
            spec.update(_participant_arena_params(pid_red, info_map, "red"))
            # 赛前自选部署 deployment.json：按本图与本局蓝红方提取生成规范化单方文件传入 arena
            for side_key, pid, field in (("blue", pid_blue, "blue_deployment"), ("red", pid_red, "red_deployment")):
                src_dep = info_map[pid].get("deployment")
                if src_dep:
                    out_dep = batch_dir / "deployments" / f"{_safe_name(pid)}-{side_key}-{_safe_name(leg['map_id'])}-{leg['leg']}.json"
                    written = tstore.write_side_deployment_json(src_dep, leg["map_id"], side_key, out_dep)
                    if written is not None:
                        spec[field] = str(written.resolve())
            ctx = dict(ctx_base, log_path=str(batch_dir / "logs" / (safe + ".log")),
                       game_timeout_seconds=float(m7.get("game_timeout_seconds") or 1800))
            out = run_fn(spec, ctx)
            if out.get("cancelled") or cancel.get("cancelled"):
                cancelled_flag = True
                say("对局被取消：%s vs %s（已完成的局已冻结入库，下次自动续跑）" % (pid_blue, pid_red), "err")
                break
            if not out.get("ok"):
                msg = "对局失败 %s vs %s (%s)：%s" % (pid_blue, pid_red, leg["map_id"], out.get("error"))
                batch_errors.append(msg)
                say("✗ " + msg, "err")
                break

            mr = out["result"]
            if tstore.sha256_file(spec["result_json"]) is None:  # pragma: no cover
                raise PipelineError("结果文件读取失败")
            row = {
                "match_key": key, "half": half, "map_id": leg["map_id"], "seed": int(leg["seed"]),
                "turns": int(leg["turns"]), "blue": pid_blue, "red": pid_red,
                "blue_sha": active_sha[pid_blue], "red_sha": active_sha[pid_red],
                "winner": mr["winner"], "verdict": mr.get("verdict") or "",
                "grade_code": mr.get("grade_code") or "",
                "remaining_blue": float(mr["remaining"]["blue"]), "remaining_red": float(mr["remaining"]["red"]),
                "total_blue": float(mr["totals"]["blue"]), "total_red": float(mr["totals"]["red"]),
                "turns_played": int(mr.get("turns", 0)), "finished": 1 if mr.get("finished") else 0,
                "result_path": str(Path(spec["result_json"]).resolve()),
                "result_sha256": tstore.sha256_file(spec["result_json"]),
                "replay_path": str(Path(spec["replay_json"]).resolve()),
                "replay_sha256": tstore.sha256_file(spec["replay_json"]),
                "batch_id": batch_id, "created_at": time.time(),
            }
            # 回放元数据里额外记录半场号与身份（不破坏 format_version=1 结构，只校验文件存在与基本字段）
            store.insert_match(row)
            new_done += 1
            say("  [%d/%d] ✓ %s  %s(blue) vs %s(red) → 胜者 %s · %s · 总分 %.2f:%.2f · 已冻结入库" % (
                new_done, len(to_run), leg["map_id"], pid_blue, pid_red, mr.get("winner"),
                mr.get("verdict", ""), float(mr["totals"]["blue"]), float(mr["totals"]["red"])), "ok")

        # 6. 汇总当前全部已冻结对局、计算 S 与加权总分、冻结本批个人分数
        stats, _exp_by_model, full_complete = compute_half_view(store, half, half_cfg, weights)
        active_rows = [m for m in store.active_matches(half, half_cfg["maps"], half_cfg["turns"])
                       if m["blue"] in half_cfg["participants"] and m["red"] in half_cfg["participants"]]
        recs = [store.match_row_to_record(m) for m in active_rows]
        tstore.write_jsonl_atomic(batch_dir / "results.jsonl", recs)

        present_logical = {_logical_key(r) for r in active_rows}
        status_str = "slice-frozen"
        if cancelled_flag or batch_errors:
            status_str = "partial"
        elif full_complete:
            status_str = "complete-frozen"

        target_scores_summary = {}
        for cid in selected_ids:
            st = stats[cid]
            payload = {
                "contestant": cid, "half": half, "batch_id": batch_id, "frozen": True,
                "computed_at": time.time(), "bot_tree_sha256": active_sha[cid],
                "s": st.get("s"), "series_count": st.get("series_count", 0),
                "wins": st.get("wins"), "draws": st.get("draws"), "losses": st.get("losses"),
                "legs_used": st.get("legs_used"), "expected_legs": st.get("expected_legs"),
                "complete": bool(st.get("complete")),
                "full_half_complete": bool(full_complete),
                "series_details": st.get("series_details", []),
            }
            if half == 2 and st.get("s_up") is not None and st.get("s") is not None:
                payload.update({"s_up": st["s_up"], "delta": st["delta"],
                                "total": st["total"], "w1": st["w1"], "w2": st["w2"]})
            p = batch_dir / "scores" / ("%s.json" % _safe_name(cid))
            fsha = tstore.write_json_atomic(p, payload)
            store.save_score_record(batch_id, cid, half, st, bool(st.get("complete")), p.resolve(), fsha)
            target_scores_summary[cid] = payload
            extra = ""
            if half == 2 and st.get("s_up") is not None:
                extra = "，S上=%s，进步 D=%+.4f，加权总分=%.4f" % (
                    ("%.4f" % st["s_up"]) if st["s_up"] is not None else "—",
                    st["delta"], st["total"]) if st.get("total") is not None else ""
            say("  冻结得分记录：%s 第 %d 半场 S=%s（系列数 %d，%s）%s" % (
                cid, half, ("%.4f" % st["s"]) if st.get("s") is not None else "—",
                st.get("series_count", 0), "本模型赛程已齐" if st.get("complete") else "部分赛程",
                extra), "ok")

        rows = publish_half_standings(store, half, stats, full_complete, batch_id, weights)
        summary = {
            "batch_id": batch_id, "half": half, "status": status_str, "frozen": True,
            "full_half_complete": bool(full_complete), "new_matches": new_done,
            "reused_matches_for_slice": reused_for_slice, "total_active_matches_in_half": len(recs),
            "targets": target_scores_summary, "standings": rows, "errors": batch_errors,
            "cancelled": cancelled_flag,
        }
        tstore.write_json_atomic(batch_dir / "summary.json", summary)
        manifest_sha, _ = tstore.finalize_batch_files(batch_dir)
        store.record_batch(batch_id, half, scope, selected_ids, status_str, batch_dir,
                           manifest_sha, summary)

        say("— 批次已封存：%s" % batch_dir, "ok")
        say("  三保险：tournament.sqlite3（批次 %s） + summary.json/results.jsonl/原始 JSON + manifest SHA-256 %s…" % (
            batch_id, manifest_sha[:16]), "dim")

        if half == 1 and full_complete:
            say("✓ 上半场全赛程已齐！正式排名已冻结并发布到 half1-standings.json/.md", "ok")
            alloc = tstore.allocate_all_from_half1(
                store, int(m7["selftest"]["max_points"]), int(m7["selftest"]["min_points"]))
            for cid, a in alloc.items():
                say("  分配自测积分：%s（上半场第 %d 名）→ %d 积分" % (cid, a["half1_rank"], a["allocated"]), "ok")
        elif half == 2 and full_complete:
            say("✓ 下半场全赛程已齐！最终加权总分榜已发布到 half2-final-standings.json/.md", "ok")
        else:
            say("提示：该半场全赛程尚未集齐（当前完成 %d 个模型逻辑对局）。可继续在裁判台勾选其他单个模型补跑，"
                "或全选一次跑完剩余对局。已跑对局不会重复。" % len(present_logical), "dim")

        if cancelled_flag or batch_errors:
            contest_pipeline.last_exit_code = 1
            _emit_exit(emit, 1, "比赛未完整跑完（%s），已完成对局已冻结保留，可重新运行续跑" % status_str)
            return batch_dir
        contest_pipeline.last_exit_code = 0
        _emit_exit(emit, 0, None)
        return batch_dir
    except Exception as e:  # noqa: BLE001
        contest_pipeline.last_exit_code = 1
        msg = str(e)
        _emit_line(emit, "✗ 比赛编排终止：%s" % msg, "err")
        _emit_exit(emit, 1, msg)
        return None


contest_pipeline.last_exit_code = 1


def _safe_name(s: str) -> str:
    return "".join(ch if ch.isalnum() or ch in ("-", "_", "@", ".") else "_" for ch in s)[:80]


def _competition_maps_full() -> list[str]:
    try:
        d = tstore.read_json(service.ENGINE / "tournament" / "config.json")
        maps = d.get("maps", {}).get("competition") or []
        if maps:
            return list(maps)
    except Exception:  # noqa: BLE001
        pass
    return sorted(p.stem for p in (service.ENGINE / "Maps").glob("c*-*.json"))


def _scan_contestants(root: Path) -> dict[str, Path]:
    root = Path(root)
    out: dict[str, Path] = {}
    if not root.is_dir():
        return out
    candidates = [root] if (root / "workspace").is_dir() or service.main_source_dir(root)[0] else [
        p for p in sorted(root.iterdir()) if p.is_dir() and not p.name.startswith("_")
        and p.name not in NON_CONTESTANT_DIRS]
    for p in candidates:
        # 选手目录本身或直接含选手包的工作区；排除 match-records 里的缓存目录
        if service.main_source_dir(p)[0] is not None or (p / "workspace").is_dir():
            out[p.name] = p.resolve()
    return out


# ---------------------------------------------------------------- 下半场发卷
def issue_half2_package(ws: Path, record_base: Path, scope: str = "official",
                        go_exe: str | None = None, arena_bin=None) -> list[str]:
    ws = Path(ws)
    store = tstore.Store(record_base)
    meta = store.standings_meta(1)
    if not meta or not meta.get("frozen"):
        raise service.NotReady("第 1 半场正式排名尚未冻结发布（需全赛程跑完），不能发下半场卷。")
    m7 = service.m7_config()
    alloc = tstore.allocate_all_from_half1(
        store, int(m7["selftest"]["max_points"]), int(m7["selftest"]["min_points"]))
    ranking = store.standings(1)
    if ws.name not in alloc:
        raise service.NotReady("该模型不在已冻结的上半场榜中（可能未参加第 1 半场）。")

    arena_bin = Path(arena_bin) if arena_bin else platform_mod.ensure_arena_bin(
        service.ENGINE, store.record_base, go_exe)
    budget_row = store.budget_status(ws.name)
    me_row = next(r for r in ranking if r["contestant"] == ws.name)

    h1_cfg = store.get_half_config(1) or {}
    my_matches = [store.match_row_to_record(m) for m in store.active_matches(1, h1_cfg.get("maps"))
                  if m["blue"] == ws.name or m["red"] == ws.name]
    # 只附路径与摘要，模型自己用回放器查看
    replay_list = [{"map_id": m["map_id"], "blue": m["blue"], "red": m["red"], "winner": m["winner"],
                    "verdict": m.get("verdict"), "totals": m.get("totals"), "remaining": m.get("remaining"),
                    "replay_json": m.get("replay")} for m in my_matches]

    platform_cfg = {
        "contestant": ws.name, "ws_path": str(ws.resolve()),
        "record_base": str(store.record_base), "engine_dir": str(service.ENGINE.resolve()),
        "maps_dir": str((service.ENGINE / "Maps").resolve()), "arena_bin": str(arena_bin),
        "go_exe": go_exe or platform_mod.find_go_exe(None),
        "platform_script": str(APP_DIR / "arena_platform.py"),
        "results_root": str((ws / "workspace" / "platform-results").resolve()),
        "selftest_cfg": m7["selftest"],
    }

    standings_json = json.dumps({"half": 1, "weights": m7["score_weights"], "rows": ranking}, ensure_ascii=False, indent=2)
    my_matches_json = json.dumps({"contestant": ws.name, "matches": replay_list}, ensure_ascii=False, indent=2)
    lines = [
        "# %s · 上半场成绩与下半场简报\n" % ws.name,
        "## 你的上半场结果",
        "- 排名：**第 %d 名**（S上 = %.4f）" % (me_row["rank"], float(me_row["s"] or 0)),
        "- 分配到的下半场本地对战平台**自测积分**：**%d 分**（名次越靠前积分越多）。" % budget_row["allocated"],
        "- 积分费率：每开始 1 局自测扣 `max(1, ceil(turns / %d))` 积分。" % int(m7["selftest"]["turns_per_point"]),
        "\n## 上半场完整排名榜\n",
    ]
    for r in ranking:
        lines.append("- 第 %d 名：`%s`  S=%.4f（系列胜/平/负 %d/%d/%d）" % (
            r["rank"], r["contestant"], float(r["s"] or 0), r["wins"], r["draws"], r["losses"]))
    lines += [
        "\n## 你的上半场对局回放（供复盘）",
        "下面是你在上半场参与的对局回放 JSON 路径（完整列表见 `half1-my-matches.json`）。",
        "用 `arena/arena.exe replay --in <路径> --html out.html --verify` 生成浏览器回放器逐帧查看：\n",
    ]
    for m in my_matches[:20]:
        lines.append("- %s  %s vs %s → %s：%s" % (m["map_id"], m["blue"], m["red"], m["winner"], m.get("replay")))
    lines.append("\n详细本地对战平台用法、自测额度规则和最终总分公式见 `prompt-half2.md`。\n")
    got = service.issue_half2_with_briefing(ws, platform_cfg, "\n".join(lines), {
        "half1-standings.json": standings_json, "half1-my-matches.json": my_matches_json})
    return got


def issue_half2_all(root: Path, record_base: Path, scope: str = "official",
                    go_exe: str | None = None, only_ids: list[str] | None = None,
                    arena_bin=None) -> dict[str, list[str]]:
    root = Path(root)
    out = {}
    for cid, ws in sorted(_scan_contestants(root).items()):
        if only_ids and cid not in only_ids:
            continue
        out[cid] = issue_half2_package(ws, record_base, scope, go_exe, arena_bin=arena_bin)
    return out


# ---------------------------------------------------------------- Glicko-2 与 R-1.5（纯 Python 参考）
def series_outcome(matches: list, a: str, b: str, map_id: str) -> dict:
    recs = []
    for m in matches:
        if isinstance(m, dict) and "blue_sha" in m and "remaining_blue" in m:
            rec = tstore.Store.match_row_to_record(m)
        else:
            rec = m
        pair = {rec.get("blue"), rec.get("red")}
        if rec.get("map_id") == map_id and pair == {a, b}:
            recs.append(rec)
    if not recs:
        raise ValueError("找不到 %s vs %s 在地图 %s 上的对局记录" % (a, b, map_id))
    lo, hi = (a, b) if a <= b else (b, a)
    ser = tstore.build_series(recs)[0]
    sa = ser["score_a"] if a == lo else (1.0 - ser["score_a"])
    return {"map_id": map_id, "a": a, "b": b, "legs": ser["legs"], "complete": ser["complete"],
            "winner": ser["winner"], "score_a": round(sa, 6),
            "score_b": round(1.0 - sa, 6), "method": ser["method"],
            "details": ser["details"]}


def glicko2_update_period(players: dict, games: list, tau: float = 0.5) -> None:
    """标准 Glicko-2 单 rating period 原地更新 players。

    players: {id: {"rating":1500, "rd":350, "vol":0.06}}（vol 兼容键名 sigma）
    games:   [{"a": id, "b": id, "score_a": 1|0.5|0}] 或 (a, b, score_a)
    """
    scale = 173.7178

    def norm_p(p):
        if isinstance(p, dict):
            return float(p.get("rating", 1500)), float(p.get("rd", 350)), float(p.get("vol", p.get("sigma", 0.06)))
        r, rd = p[0], p[1]
        v = p[2] if len(p) > 2 else 0.06
        return float(r), float(rd), float(v)

    def to_glicko(r, rd):
        return (r - 1500.0) / scale, rd / scale

    def from_glicko(mu, phi):
        return 1500.0 + scale * mu, scale * phi

    def g_phi(phi):
        return 1.0 / math.sqrt(1.0 + 3.0 * phi * phi / (math.pi * math.pi))

    def e_mu(mu, muj, phi_j):
        return 1.0 / (1.0 + math.exp(-g_phi(phi_j) * (mu - muj)))

    conv = {pid: norm_p(val) for pid, val in players.items()}
    contribs: dict[str, list] = {pid: [] for pid in conv}
    for gm in games:
        if isinstance(gm, dict):
            a, b, sa = gm["a"], gm["b"], float(gm["score_a"])
        else:
            a, b, sa = gm[0], gm[1], float(gm[2])
        if a not in conv or b not in conv:
            raise KeyError("game 引用了未登记的选手：%s 或 %s" % (a, b))
        mu_a, phi_a = to_glicko(conv[a][0], conv[a][1])
        mu_b, phi_b = to_glicko(conv[b][0], conv[b][1])
        ea = e_mu(mu_a, mu_b, phi_b)
        ga = g_phi(phi_b)
        v = 1.0 / (ga * ga * ea * (1.0 - ea))
        delta = v * ga * (sa - ea)
        contribs[a].append((v, delta, phi_b))
        eb = e_mu(mu_b, mu_a, phi_a)
        gb = g_phi(phi_a)
        vb = 1.0 / (gb * gb * eb * (1.0 - eb))
        deltab = vb * gb * ((1.0 - sa) - eb)
        contribs[b].append((vb, deltab, phi_a))

    tau2 = tau * tau
    for pid, (r0, rd0, vol0) in conv.items():
        mu, phi = to_glicko(r0, rd0)
        cs = contribs[pid]
        if not cs:
            phi2 = phi * phi
            phi_new = math.sqrt(phi2 + vol0 * vol0)
            new_r, new_rd = from_glicko(mu, min(phi_new, 350.0 / scale))
        else:
            v_inv = sum(c[0] for c in cs)
            v = 1.0 / v_inv
            delta = v * sum(c[1] for c in cs)
            phi2 = phi * phi
            vol = vol0
            a_coef = math.log(vol * vol)
            eps = 1e-6

            def f(x):
                ex = math.exp(x)
                num = ex * (delta * delta - phi2 - v - ex)
                den = 2.0 * (phi2 + v + ex) ** 2
                return num / den - (x - a_coef) / tau2

            if delta * delta > phi2 + v:
                b_val = math.log(delta * delta - phi2 - v)
            else:
                k = 1
                while f(a_coef - k * tau) < 0 and k < 100:
                    k += 1
                b_val = a_coef - k * tau
            fa, fb = f(a_coef), f(b_val)
            xa, xb = a_coef, b_val
            while abs(xb - xa) > eps:
                xc = xa + (xa - xb) * fa / (fb - fa)
                fc = f(xc)
                if fc * fb < 0:
                    xa, fa = xb, fb
                else:
                    fa /= 2.0
                xb, fb = xc, fc
            new_vol = math.exp(xa / 2.0)
            phi_star = math.sqrt(phi2 + new_vol * new_vol)
            denom = 1.0 / (1.0 / (phi_star * phi_star) + 1.0 / v)
            phi_new = math.sqrt(denom)
            g_sum = 0.0
            for gm in games:
                if isinstance(gm, dict):
                    ga_id, gb_id, sa = gm["a"], gm["b"], float(gm["score_a"])
                else:
                    ga_id, gb_id, sa = gm[0], gm[1], float(gm[2])
                if ga_id != pid and gb_id != pid:
                    continue
                s_self = sa if ga_id == pid else (1.0 - sa)
                opp = gb_id if ga_id == pid else ga_id
                mu_o, phi_o = to_glicko(conv[opp][0], conv[opp][1])
                g_sum += g_phi(phi_o) * (s_self - e_mu(mu, mu_o, phi_o))
            mu_new = mu + phi_new * phi_new * g_sum
            new_r, new_rd = from_glicko(mu_new, min(phi_new, 350.0 / scale))
            vol0 = new_vol
        if isinstance(players[pid], dict):
            players[pid].update({"rating": round(new_r, 4), "rd": round(new_rd, 4), "vol": round(vol0, 6)})
        else:
            players[pid] = [round(new_r, 4), round(new_rd, 4), round(vol0, 6)]
