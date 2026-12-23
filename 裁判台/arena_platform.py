#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""Firefight M7 · 本地对战平台（自测专用）。

职责边界：
  · 给下半场选手在本地自测使用。比赛对象 = 其他模型**上半场冻结封存**的 bot（从 DB active_freezes 取）。
  · 模型可指定交战对手（--opponent，可多次或逗号分隔，all 表示全部其他模型）和轮次（--turns = 单局回合数），
    另可指定每对手局数 --games（默认 2，奇偶换边）与地图 --map（可多次）。
  · 自测积分预算由上半场正式排名决定（第 1 名最多、末名最少），按「每开始一局扣一次积分」原子记账，
    积分不足时绝不超支：中途余额不够则优雅停手并返回已完成的所有对局结果；一局都付不起则拒绝并退出码 4。
  · 每次自测返回完整结果（每场胜负/判定/分项得分/剩余战力/逐回合摘要 + 汇总），并落盘 M5 选手包回放器
    可直接读取的回放 JSON（`arena replay --in ... --html ...` 可直接播放/复核）。
  · 模式：
      纯 CLI（正式/比赛脚本调用）：`python arena_platform.py ... match --opponent all --turns 60`
      调试模式（带本地 WebUI）：`python arena_platform.py ... serve --debug --port 0`
    平台绝不监听非回环地址（强制 127.0.0.1），自测记录独立存放，不写入任何正式半场成绩。
"""

from __future__ import annotations

import argparse
import json
import math
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Callable

APP_DIR = Path(__file__).resolve().parent
if str(APP_DIR) not in sys.path:
    sys.path.insert(0, str(APP_DIR))

import tournament_store as tstore  # noqa: E402

EXIT_OK = 0
EXIT_ERROR = 2
EXIT_BUDGET = 4
EXIT_ENGINE = 5


class PlatformError(Exception):
    def __init__(self, code: str, message: str):
        super().__init__(message)
        self.code = code


# ---------------------------------------------------------------- 进程 / 编译工具
def find_go_exe(preferred: str | None = None) -> str:
    if preferred and Path(preferred).is_file():
        return preferred
    hit = shutil.which("go")
    if hit:
        return hit
    for cand in (r"C:\Program Files\Go\bin\go.exe",
                 os.path.expandvars(r"%LOCALAPPDATA%\Programs\Go\bin\go.exe"), "/usr/local/go/bin/go"):
        if Path(cand).is_file():
            return cand
    raise PlatformError("GO_NOT_FOUND", "找不到 go 编译器，请配置 PATH 或在配置里指定 go_exe。")


def _copy_engine_sources(engine: Path, mod_dir: Path) -> None:
    mod_dir.mkdir(parents=True, exist_ok=True)
    shutil.copy2(engine / "go.mod", mod_dir / "go.mod")
    for p in (engine / "internal").rglob("*.go"):
        if p.name.endswith("_test.go"):
            continue
        rel = p.relative_to(engine)
        dst = mod_dir / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(p, dst)


def _engine_code_digest(engine: Path) -> str:
    entries = []
    for p in sorted(engine.rglob("*.go")):
        if p.name.endswith("_test.go"):
            continue
        rel = p.relative_to(engine).as_posix()
        if rel.startswith("workspace/") or rel.startswith("bin/"):
            continue
        entries.append([rel, tstore.sha256_file(p)])
    return tstore.digest_obj(entries)


def ensure_arena_bin(engine_dir: Path, record_base: Path, go_exe: str | None = None) -> Path:
    engine_dir = Path(engine_dir).resolve()
    go_exe = find_go_exe(go_exe)
    out_dir = Path(record_base) / "bin"
    out_dir.mkdir(parents=True, exist_ok=True)
    exe = out_dir / ("arena.exe" if os.name == "nt" else "arena")
    stamp = out_dir / "arena.build.json"
    digest = _engine_code_digest(engine_dir)
    if exe.is_file() and stamp.is_file():
        try:
            if json.loads(stamp.read_text(encoding="utf-8")).get("digest") == digest:
                return exe
        except Exception:  # noqa: BLE001
            pass
    with tempfile.TemporaryDirectory(prefix="ff-arena-build-") as td:
        tmp_exe = Path(td) / exe.name
        p = subprocess.run([go_exe, "build", "-o", str(tmp_exe), "./cmd/arena"],
                           cwd=str(engine_dir), capture_output=True, text=True,
                           encoding="utf-8", errors="replace", timeout=180)
        if p.returncode != 0:
            raise PlatformError("ARENA_BUILD_FAIL", "引擎 arena 编译失败：\n" + (p.stderr or p.stdout)[-2000:])
        shutil.copy2(tmp_exe, exe)
    tstore.write_json_atomic(stamp, {"digest": digest, "built_at": time.time()})
    return exe


def compile_bot_exe(source_dir: Path, tree_sha: str, cache_root: Path,
                    engine_dir: Path, go_exe: str | None = None) -> Path:
    """把冻结/候选源码目录里的 package main 源码编译成 bot 可执行文件（按源码树 SHA-256 缓存）。"""
    source_dir = Path(source_dir)
    cache_root = Path(cache_root) / tree_sha[:32]
    exe_name = "bot.exe" if os.name == "nt" else "bot"
    cached = cache_root / exe_name
    ok_file = cache_root / "build-ok.json"
    if cached.is_file() and ok_file.is_file():
        try:
            if json.loads(ok_file.read_text(encoding="utf-8")).get("tree_sha256") == tree_sha:
                return cached
        except Exception:  # noqa: BLE001
            pass
    cache_root.mkdir(parents=True, exist_ok=True)
    go_exe = find_go_exe(go_exe)
    with tempfile.TemporaryDirectory(prefix="ff-bot-build-") as td:
        mod = Path(td)
        _copy_engine_sources(Path(engine_dir), mod)
        cmd_dir = mod / "botcmd"
        cmd_dir.mkdir(parents=True, exist_ok=True)
        go_files = [p for p in sorted(source_dir.rglob("*.go")) if not p.name.endswith("_test.go")
                    and "arena" not in p.relative_to(source_dir).parts]
        if not go_files:
            raise PlatformError("BOT_NO_GO", "源码目录 %s 中没有可编译的 .go 文件" % source_dir)
        for p in go_files:
            rel = p.relative_to(source_dir)
            dst = cmd_dir / rel
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(p, dst)
        tmp_exe = mod / exe_name
        p = subprocess.run([go_exe, "build", "-trimpath", "-o", str(tmp_exe), "./botcmd"],
                           cwd=str(mod), capture_output=True, text=True,
                           encoding="utf-8", errors="replace", timeout=120)
        if p.returncode != 0:
            raise PlatformError("BOT_BUILD_FAIL", "bot 编译失败（%s）：\n%s" % (
                tree_sha[:12], (p.stderr or p.stdout)[-2000:]))
        final_tmp = cache_root / (exe_name + ".tmp")
        shutil.copy2(tmp_exe, final_tmp)
        os.replace(final_tmp, cached)
    tstore.write_json_atomic(ok_file, {"tree_sha256": tree_sha, "built_at": time.time()})
    return cached


def _find_candidate_source(ws: Path) -> Path:
    pkg = ws / "workspace"
    cands = [pkg / "submission", pkg / "bot", ws / "submission", ws / "bot"]
    for d in cands:
        if d.is_dir():
            for f in d.glob("*.go"):
                if f.name.endswith("_test.go"):
                    continue
                txt = f.read_text(encoding="utf-8", errors="replace")
                if "package main" in txt and "func main(" in txt:
                    return d
    raise PlatformError("NO_CANDIDATE", "工作区 %s 里找不到 bot 源码（检查 bot/main.go 或 submission/*.go）。" % ws)


def default_maps_dir(engine_dir: Path) -> Path:
    return Path(engine_dir) / "Maps"


def resolve_map_id(maps_dir: Path, map_id: str | None) -> str:
    maps_dir = Path(maps_dir)
    if not map_id:
        raise PlatformError("NO_MAP", "地图 ID 为空")
    if (maps_dir / (map_id + ".json")).is_file():
        return map_id
    hits = sorted(p.stem for p in maps_dir.glob(map_id + "-*.json"))
    if len(hits) == 1:
        return hits[0]
    if len(hits) > 1:
        exact_prefix = [h for h in hits if h.split("-")[0] == map_id]
        if len(exact_prefix) == 1:
            return exact_prefix[0]
        raise PlatformError("MAP_AMBIGUOUS", "地图前缀 %s 匹配到多张图：%s" % (map_id, hits))
    raise PlatformError("MAP_NOT_FOUND", "找不到地图 %s（目录 %s）" % (map_id, maps_dir))


def competition_map_pool(engine_dir: Path) -> list[str]:
    try:
        d = json.loads((Path(engine_dir) / "tournament" / "config.json").read_text(encoding="utf-8"))
        m = d.get("maps", {}).get("competition") or []
        if m:
            return list(m)
    except Exception:  # noqa: BLE001
        pass
    return sorted(p.stem for p in default_maps_dir(engine_dir).glob("c*-*.json"))


# ---------------------------------------------------------------- 默认对局执行器（arena 纯 CLI）
def run_arena_cli(arena_bin: Path, engine_dir: Path, maps_dir: Path, spec: dict, timeout: float) -> dict:
    rp = Path(spec["result_json"])
    vp = Path(spec["replay_json"])
    rp.parent.mkdir(parents=True, exist_ok=True)
    vp.parent.mkdir(parents=True, exist_ok=True)
    argv = [str(arena_bin), "run", "--map", spec["map_id"], "--map-dir", str(maps_dir),
            "--seed", str(int(spec["seed"])), "--turns", str(int(spec["turns"])),
            "--blue", spec.get("blue_country", "CN"), "--red", spec.get("red_country", "RU"),
            "--blue-name", spec["blue"], "--red-name", spec["red"],
            "--record", str(vp), "--result-json", str(rp)]
    if spec.get("blue_bot"):
        argv += ["--bot-blue", str(spec["blue_bot"])]
        if spec.get("blue_level"):
            argv += ["--blue-level", spec["blue_level"]]
        if spec.get("blue_orbat"):
            argv += ["--orbat-blue", str(spec["blue_orbat"])]
        if spec.get("blue_deployment"):
            argv += ["--deployment-blue", str(spec["blue_deployment"])]
    else:
        argv += ["--blue-level", spec.get("blue_level") or "medium"]
    if spec.get("red_bot"):
        argv += ["--bot-red", str(spec["red_bot"])]
        if spec.get("red_level"):
            argv += ["--red-level", spec["red_level"]]
        if spec.get("red_orbat"):
            argv += ["--orbat-red", str(spec["red_orbat"])]
        if spec.get("red_deployment"):
            argv += ["--deployment-red", str(spec["red_deployment"])]
    else:
        argv += ["--red-level", spec.get("red_level") or "medium"]
    try:
        p = subprocess.run(argv, cwd=str(engine_dir), capture_output=True, text=True,
                           encoding="utf-8", errors="replace", timeout=timeout)
    except subprocess.TimeoutExpired:
        return {"ok": False, "error": "arena 对局超过墙钟上限 %ds 被终止" % int(timeout)}
    if p.returncode != 0 or not rp.is_file():
        return {"ok": False, "error": "arena run 退出码 %s：%s" % (p.returncode, (p.stderr or p.stdout)[-1200:])}
    try:
        mr = tstore.read_json(rp)
        rf = tstore.read_json(vp)
    except Exception as e:  # noqa: BLE001
        return {"ok": False, "error": "结果或回放 JSON 读取失败：%s" % e}
    return {"ok": True, "result": mr, "replay": rf, "stdout_tail": (p.stdout or "")[-600:]}


def render_replay_html(arena_bin: Path, engine_dir: Path, replay_path: Path, html_path: Path) -> bool:
    try:
        p = subprocess.run([str(arena_bin), "replay", "--in", str(replay_path),
                            "--html", str(html_path), "--verify"],
                           cwd=str(engine_dir), capture_output=True, text=True,
                           encoding="utf-8", errors="replace", timeout=90)
        return p.returncode == 0 and Path(html_path).is_file()
    except Exception:  # noqa: BLE001
        return False


# ---------------------------------------------------------------- 平台核心
class SelftestPlatform:
    def __init__(self, config: dict, runner: Callable[[dict, float], dict] | None = None,
                 arena_bin: Path | None = None):
        self.cfg = config
        self.contestant = config["contestant"]
        self.ws = Path(config["ws_path"])
        self.store = tstore.Store(config["record_base"])
        self.engine_dir = Path(config["engine_dir"]).resolve()
        self.maps_dir = Path(config.get("maps_dir") or default_maps_dir(self.engine_dir)).resolve()
        self.results_root = Path(config.get("results_root") or
                                 (self.ws / "workspace" / "platform-results")).resolve()
        m7_defaults = self._load_m7_defaults()
        self.scfg = dict(m7_defaults.get("selftest", {}), **(config.get("selftest_cfg") or {}))
        self.runner = runner or (lambda spec, timeout: run_arena_cli(
            self._arena_bin(), self.engine_dir, self.maps_dir, spec, timeout))
        self._arena_override = arena_bin
        self.go_exe = config.get("go_exe") or None

    @staticmethod
    def _load_m7_defaults() -> dict:
        try:
            return json.loads((APP_DIR.parent / "Dev" / "Src_go" / "tournament" / "config.json")
                              .read_text(encoding="utf-8")).get("m7") or {}
        except Exception:  # noqa: BLE001
            return {}

    def _arena_bin(self) -> Path:
        if self._arena_override is not None:
            return Path(self._arena_override)
        if self.cfg.get("arena_bin") and Path(self.cfg["arena_bin"]).is_file():
            return Path(self.cfg["arena_bin"])
        self._arena_override = ensure_arena_bin(self.engine_dir, self.store.record_base, self.go_exe)
        return self._arena_override

    # ---------------- 预算与对手
    def cost_per_game(self, turns: int) -> int:
        tpp = max(1, int(self.scfg.get("turns_per_point", 5)))
        return max(1, int(math.ceil(int(turns) / tpp)))

    def budget(self) -> dict:
        meta = self.store.standings_meta(1)
        if not meta or not meta.get("frozen"):
            raise PlatformError("HALF1_NOT_RANKED", "上半场正式排名尚未冻结发布，自测积分尚未分配。")
        ranking = self.store.standings(1)
        by_id = {r["contestant"]: r for r in ranking}
        alloc_map = tstore.allocate_selftest_points(
            ranking, int(self.scfg.get("max_points", 2400)), int(self.scfg.get("min_points", 1200)))
        me = alloc_map.get(self.contestant)
        if not me:
            raise PlatformError("NOT_IN_HALF1", "当前模型 %s 不在已冻结的上半场榜中。" % self.contestant)
        self.store.ensure_selftest_budget(self.contestant, me["allocated"], me["half1_rank"])
        self.store.write_ledger_mirror()
        st = self.store.budget_status(self.contestant)
        st.update({
            "cost_formula": "每开始 1 局自测扣 max(1, ceil(turns / %d)) 积分（turns=单局回合数）；余额不足不再开新局。" % int(
                self.scfg.get("turns_per_point", 5)),
            "half1_s": by_id[self.contestant]["s"],
            "selftest_affects_official_score": False,
        })
        return st

    def opponents(self, include_baselines_when_empty: bool = True) -> list[dict]:
        freezes = self.store.active_freeze_rows(1)
        ranks = {r["contestant"]: r for r in self.store.standings(1)}
        out = []
        for cid, f in freezes.items():
            if cid == self.contestant:
                continue
            rk = ranks.get(cid, {})
            out.append({"id": cid, "kind": "half1_bot", "label": cid,
                        "half1_rank": rk.get("rank"), "half1_s": rk.get("s"),
                        "tree_sha256": f["tree_sha256"], "snapshot_dir": f["snapshot_dir"],
                        "country": f.get("country") or "CN"})
        out.sort(key=lambda x: (x["half1_rank"] is None, x["half1_rank"] or 999, x["id"]))
        if not out and include_baselines_when_empty:
            for lvl in ("medium", "strong"):
                bid = "baseline@" + lvl
                out.append({"id": bid, "kind": "baseline", "label": bid + "（官方基准陪练，无其他上半场模型时提供）",
                            "level": lvl, "country": "RU", "tree_sha256": "baseline:" + lvl})
        return out

    def status_dict(self) -> dict:
        try:
            b = self.budget()
        except PlatformError as e:
            b = {"error_code": e.code, "error": str(e)}
        return {"ok": True, "contestant": self.contestant, "budget": b, "opponents": self.opponents()}

    # ---------------- 自测主流程
    def run(self, opponents: list[str] | None, turns: int, games: int = 2,
            maps: list[str] | None = None, seed: int | None = None, html: bool = False,
            on_progress: Callable[[str], None] | None = None) -> tuple[dict, int]:
        log = on_progress or (lambda s: print(s, file=sys.stderr, flush=True))
        try:
            budget0 = self.budget()
        except PlatformError as e:
            return ({"ok": False, "error_code": e.code, "error": str(e)}, EXIT_ERROR)

        max_turns = int(self.scfg.get("max_turns", 300))
        turns = int(turns)
        games = int(games)
        if turns < 1 or turns > max_turns:
            return ({"ok": False, "error_code": "BAD_TURNS",
                     "error": "单局回合数 turns 需在 1~%d 之间，收到 %d" % (max_turns, turns)}, EXIT_ERROR)
        max_gpo = int(self.scfg.get("max_games_per_opponent", 20))
        if games < 1 or games > max_gpo:
            return ({"ok": False, "error_code": "BAD_GAMES",
                     "error": "每个对手局数 games 需在 1~%d 之间，收到 %d" % (max_gpo, games)}, EXIT_ERROR)

        avail = {o["id"]: o for o in self.opponents()}
        if not opponents or [str(x).strip() for x in opponents] == ["all"] or "all" in (opponents or []):
            opp_ids = list(avail.keys())
        else:
            opp_ids = []
            for raw in opponents:
                for piece in str(raw).split(","):
                    piece = piece.strip()
                    if piece and piece not in opp_ids:
                        opp_ids.append(piece)
        bad = [x for x in opp_ids if x not in avail]
        if bad:
            return ({"ok": False, "error_code": "BAD_OPPONENT",
                     "error": "指定的对手不在可挑战的「上半场其他模型成果」中：%s（可选：%s）" % (bad, sorted(avail))}, EXIT_ERROR)
        if opp_ids and any(oid == self.contestant for oid in opp_ids):
            return ({"ok": False, "error_code": "SELF_OPPONENT", "error": "自测对手必须是其他模型的上半场成果"}, EXIT_ERROR)
        if not opp_ids:
            return ({"ok": False, "error_code": "NO_OPPONENT", "error": "没有可交战的对手"}, EXIT_ERROR)

        pool = [m for m in competition_map_pool(self.engine_dir)
                if (self.maps_dir / (m + ".json")).is_file()]
        raw_maps = maps or [pool[0] if pool else "c01-burghaun"]
        try:
            map_ids = []
            for m in raw_maps:
                rm = resolve_map_id(self.maps_dir, m)
                if rm not in map_ids:
                    map_ids.append(rm)
        except PlatformError as e:
            return ({"ok": False, "error_code": e.code, "error": str(e)}, EXIT_ERROR)

        max_total = int(self.scfg.get("max_total_games_per_run", 60))
        planned = len(opp_ids) * games * len(map_ids)
        if planned > max_total:
            return ({"ok": False, "error_code": "TOO_MANY_GAMES",
                     "error": "单次自测最多 %d 局（本次计划 %d 局），请减少对手/局数/地图" % (max_total, planned)}, EXIT_ERROR)

        unit_cost = self.cost_per_game(turns)
        if int(budget0["balance"]) < unit_cost:
            return ({"ok": False, "error_code": "BUDGET_EXHAUSTED",
                     "error": "自测积分不足：当前余额 %d，跑 1 局（turns=%d）需 %d 积分" % (
                         budget0["balance"], turns, unit_cost),
                     "budget": budget0, "planned_games": planned, "completed_games": 0}, EXIT_BUDGET)

        # 编译候选 bot 与对手 bot（失败时不扣对局积分）
        try:
            bot_args, bot_meta = self._prepare_participants(opp_ids, avail, log)
        except PlatformError as e:
            return ({"ok": False, "error_code": e.code, "error": str(e)}, EXIT_ENGINE)

        run_id = time.strftime("%Y%m%d-%H%M%S") + "-" + uuid.uuid4().hex[:6]
        out_dir = self.results_root / run_id
        (out_dir / "matches").mkdir(parents=True, exist_ok=True)
        (out_dir / "replays").mkdir(parents=True, exist_ok=True)
        base_seed = int(seed if seed is not None else self.scfg.get("default_seed", 20261223))
        cand_country = bot_meta["candidate"]["country"]

        request_info = {"run_id": run_id, "contestant": self.contestant, "opponents": opp_ids,
                        "turns": turns, "games_per_opponent": games, "maps": map_ids, "seed": base_seed,
                        "unit_cost_points": unit_cost, "planned_games": planned, "html": html}
        tstore.write_json_atomic(out_dir / "request.json", request_info)

        completed: list[dict] = []
        records_for_series: list[dict] = []
        stopped_reason = None
        legs_plan = []
        for map_id in map_ids:
            for oid in opp_ids:
                for gi in range(games):
                    legs_plan.append((map_id, oid, gi))
        total_planned = len(legs_plan)

        timeout_s = float(self.scfg.get("game_timeout_seconds", 900))
        for idx, (map_id, oid, gi) in enumerate(legs_plan, 1):
            # 奇偶换边：games=2 时同一对手自动打一组蓝/红互换的小系列
            cand_is_blue = (gi % 2 == 0)
            leg_seed = tstore.derive_seed(base_seed, 0, map_id, self.contestant, oid) + (gi // 2) % 10000
            leg_seed %= (2 ** 31)
            safe_opp = "".join(ch if ch.isalnum() or ch in ("-", "_", "@") else "_" for ch in oid)[:32]
            stem = "%03d-%s" % (idx, safe_opp)
            result_path = out_dir / "matches" / (stem + ".json")
            replay_path = out_dir / "replays" / (stem + ".json")
            spec = {
                "map_id": map_id, "seed": leg_seed, "turns": turns,
                "result_json": str(result_path), "replay_json": str(replay_path),
                "game_timeout_seconds": timeout_s,
            }
            side_args = self._side_args(bot_args, oid, cand_is_blue, cand_country, avail)
            spec.update(side_args)
            # 赛前自选部署：候选模型当前 deployment.json 与对手上半场冻结 deployment.json
            dep_root = out_dir / "deployments"
            dep_root.mkdir(parents=True, exist_ok=True)
            c_dep_path = None
            o_dep_path = None
            if cand_is_blue:
                c_dep_path, o_dep_path = bot_args.get("candidate_deployment"), (bot_args["opponents"][oid].get("deployment"))
            else:
                c_dep_path, o_dep_path = bot_args["opponents"][oid].get("deployment"), bot_args.get("candidate_deployment")
            for side_key, srcp, field in (("blue", c_dep_path, "blue_deployment"), ("red", o_dep_path, "red_deployment")):
                if srcp:
                    outp = dep_root / f"leg{idx}-{side_key}.json"
                    w = tstore.write_side_deployment_json(srcp, map_id, side_key, outp)
                    if w is not None:
                        spec[field] = str(w.resolve())
            spec["result_json"] = str(result_path)
            spec["replay_json"] = str(replay_path)

            ok_debit, bal_after, ledger_entry = self.store.debit_selftest(
                self.contestant, unit_cost, {"run_id": run_id, "map_id": map_id, "opponent": oid,
                                             "game_index": gi, "turns": turns, "seed": leg_seed})
            if not ok_debit:
                stopped_reason = "BUDGET_EXHAUSTED"
                log("自测积分不足（剩余 %d，单局需 %d），停止后续对局。" % (bal_after, unit_cost))
                break

            log("自测 [%d/%d] %s %s vs %s（单局回合 %d）扣 %d 分" % (
                idx, total_planned, map_id,
                self.contestant if cand_is_blue else oid,
                oid if cand_is_blue else self.contestant, turns, unit_cost))
            res = self.runner(spec, timeout_s)
            if not res.get("ok"):
                self.store.refund_selftest(self.contestant, unit_cost, {
                    "run_id": run_id, "reason": "engine_or_arena_failure",
                    "ledger_entry": ledger_entry["entry_id"] if ledger_entry else None})
                self.store.write_ledger_mirror()
                stopped_reason = "ENGINE_ERROR"
                log("引擎运行失败，本局积分已退回：" + str(res.get("error"))[-400:])
                failed_entry = {"index": idx, "error": res.get("error"), "refunded_points": unit_cost}
                completed.append({"match_index": idx, "ok": False, "failure": failed_entry})
                break

            self.store.write_ledger_mirror()
            mr = dict(res["result"])
            rf = res.get("replay") or {}
            outcome = rf.get("outcome") or {}
            turn_summaries = [t.get("summary", {}) for t in (rf.get("turns") or []) if isinstance(t, dict)]
            winner_side = mr.get("winner", "draw")
            cand_side = "blue" if cand_is_blue else "red"
            my_outcome = "draw" if winner_side == "draw" else ("win" if winner_side == cand_side else "loss")
            html_path = None
            if html:
                hp = out_dir / "replays" / (stem + ".html")
                if render_replay_html(self._arena_bin(), self.engine_dir, replay_path, hp):
                    html_path = str(hp)
            entry = {
                "match_index": idx, "ok": True, "candidate": self.contestant,
                "opponent": oid, "candidate_side": cand_side, "map_id": map_id, "seed": leg_seed,
                "turns_requested": turns, "turns_played": int(mr.get("turns", 0)), "finished": bool(mr.get("finished")),
                "blue": mr.get("blue"), "red": mr.get("red"), "winner_side": winner_side,
                "result_for_me": my_outcome,
                "verdict": mr.get("verdict"), "grade_code": mr.get("grade_code"), "grade_label": mr.get("grade_label"),
                "totals": mr.get("totals"), "remaining": mr.get("remaining"),
                "score_breakdown": {"blue": outcome.get("blue"), "red": outcome.get("red")},
                "turn_summaries": turn_summaries,
                "result_json": str(result_path), "replay_json": str(replay_path),
                "result_sha256": tstore.sha256_file(result_path),
                "replay_sha256": tstore.sha256_file(replay_path),
                "viewer_html": html_path,
            }
            completed.append(entry)
            if not mr.get("blue") or not mr.get("red"):
                mr["blue"], mr["red"] = spec["blue"], spec["red"]
            records_for_series.append(mr)

        played_ok = [e for e in completed if e.get("ok")]
        wins = sum(1 for e in played_ok if e["result_for_me"] == "win")
        draws = sum(1 for e in played_ok if e["result_for_me"] == "draw")
        losses = sum(1 for e in played_ok if e["result_for_me"] == "loss")
        budget_after = self.store.budget_status(self.contestant)
        report = {
            "ok": bool(played_ok), "run_id": run_id, "contestant": self.contestant,
            "mode": "selftest-debug-html" if html else "selftest-pure-cli",
            "spec": request_info,
            "cost_charged_points": max(0, int(budget0["balance"]) - int(budget_after["balance"])),
            "budget": budget_after,
            "summary": {
                "planned_games": total_planned, "completed_games": len(played_ok),
                "wins": wins, "draws": draws, "losses": losses,
                "win_rate": round(wins / len(played_ok), 4) if played_ok else None,
                "avg_score": round(sum(float(e["totals"]["blue"] if e["candidate_side"] == "blue" else e["totals"]["red"])
                                      for e in played_ok) / len(played_ok), 3) if played_ok else None,
                "note": "自测成绩只供模型参考，不进入任何正式半场分数或榜单。",
            },
            "stopped_reason": stopped_reason,
            "matches": completed,
            "files_dir": str(out_dir),
            "replay_format": {"format_version": rf.get("format_version", 1) if played_ok else 1,
                              "viewer_command": "arena replay --in <replay_json> --html <out.html> --verify"},
        }
        tstore.write_json_atomic(out_dir / "results.json", report)
        rec_lines = []
        for e in played_ok:
            rec_lines.append({
                "version": 1, "map_id": e["map_id"], "seed": e["seed"], "blue": e["blue"], "red": e["red"],
                "winner": e["winner_side"], "verdict": e["verdict"], "remaining": e["remaining"],
                "totals": e["totals"], "turns": e["turns_played"], "finished": e["finished"],
                "replay": e["replay_json"]})
        tstore.write_jsonl_atomic(out_dir / "results.jsonl", rec_lines)
        tstore.finalize_batch_files(out_dir)
        exit_code = EXIT_OK if played_ok else (EXIT_BUDGET if stopped_reason == "BUDGET_EXHAUSTED" else EXIT_ENGINE)
        return report, exit_code

    def _prepare_participants(self, opp_ids: list[str], avail: dict, log) -> tuple[dict, dict]:
        cache_root = self.store.record_base / "platform-cache" / "bots"
        # 候选：允许指定 bot_source_dir 覆盖，否则用当前工作区源码
        if self.cfg.get("bot_source_dir"):
            cand_src = Path(self.cfg["bot_source_dir"])
            cand_sha = tstore.tree_digest(cand_src)
        else:
            cand_src = _find_candidate_source(self.ws)
            cand_sha = tstore.tree_digest(cand_src)
        cand_orbat = cand_src / "orbat.json"
        if not cand_orbat.is_file():
            alt = Path(self.cfg.get("orbat_path") or "") if self.cfg.get("orbat_path") else None
            cand_orbat = alt if alt and alt.is_file() else None
        cand_country = str(self.cfg.get("country") or "CN").upper()
        cand_exe = compile_bot_exe(cand_src, cand_sha, cache_root, self.engine_dir, self.go_exe)
        log("候选 bot 已就绪（源码哈希 %s）" % cand_sha[:12])

        cand_dep_file = None
        for dc in (cand_src / "deployment.json",
                   Path(self.ws) / "workspace" / "deployment.json",
                   Path(self.ws) / "deployment.json",
                   Path(self.ws) / "workspace" / "submission" / "deployment.json"):
            if dc.is_file():
                cand_dep_file = dc
                break
        bot_args = {"candidate_exe": str(cand_exe), "candidate_orbat": str(cand_orbat) if cand_orbat else None,
                    "candidate_id": self.contestant,
                    "candidate_deployment": str(cand_dep_file) if cand_dep_file else None,
                    "opponents": {}}
        for oid in opp_ids:
            o = avail[oid]
            if o["kind"] == "baseline":
                bot_args["opponents"][oid] = {"exe": None, "level": o["level"], "orbat": None,
                                              "country": o.get("country") or "RU", "deployment": None}
            else:
                snap = Path(o["snapshot_dir"])
                o_exe = compile_bot_exe(snap, o["tree_sha256"], cache_root, self.engine_dir, self.go_exe)
                o_orbat = snap / "orbat.json"
                o_dep = snap / "deployment.json"
                bot_args["opponents"][oid] = {
                    "exe": str(o_exe), "level": None,
                    "orbat": str(o_orbat) if o_orbat.is_file() else None,
                    "country": o.get("country") or "CN",
                    "deployment": str(o_dep) if o_dep.is_file() else None}
            log("对手 %s 已就绪" % oid)
        meta = {"candidate": {"tree_sha256": cand_sha, "country": cand_country,
                              "exe": str(cand_exe)}}
        return bot_args, meta

    def _side_args(self, bot_args: dict, oid: str, cand_is_blue: bool, cand_country: str, avail: dict) -> dict:
        o = bot_args["opponents"][oid]
        d = {"blue_country": cand_country if cand_is_blue else o["country"],
             "red_country": o["country"] if cand_is_blue else cand_country,
             "blue": self.contestant if cand_is_blue else oid,
             "red": oid if cand_is_blue else self.contestant}
        if cand_is_blue:
            d.update({"blue_bot": bot_args["candidate_exe"],
                      "blue_orbat": bot_args["candidate_orbat"], "blue_level": None,
                      "red_bot": o["exe"], "red_orbat": o["orbat"], "red_level": o["level"]})
        else:
            d.update({"red_bot": bot_args["candidate_exe"], "red_orbat": bot_args["candidate_orbat"],
                      "red_level": None, "blue_bot": o["exe"], "blue_orbat": o["orbat"], "blue_level": o["level"]})
        return d


# ---------------------------------------------------------------- 调试 WebUI（仅 127.0.0.1）
HTML_PAGE = r"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>火力战 · 本地对战平台（调试模式）</title>
<style>
:root{color-scheme:dark}body{margin:0;background:#16181d;color:#e6e8ec;font:14px/1.5 system-ui,"Microsoft YaHei",sans-serif}
header{padding:16px 24px;background:#1f232b;border-bottom:1px solid #303642;display:flex;gap:28px;align-items:center;flex-wrap:wrap}
.card{background:#252a34;border:1px solid #343b48;border-radius:10px;padding:14px 18px}
main{display:grid;grid-template-columns:360px 1fr;gap:18px;padding:18px 24px;max-width:1600px;margin:0 auto}
h2{font-size:16px;margin:0 0 12px}label{display:block;margin:10px 0 4px;color:#aab3c2}
input[type=number],select{width:100%;box-sizing:border-box;background:#181b22;color:#e6e8ec;border:1px solid #3a4250;border-radius:6px;padding:7px}
button{background:#2f6fed;color:#fff;border:0;border-radius:7px;padding:9px 14px;cursor:pointer;font-weight:600}
button:disabled{background:#4a5262;cursor:not-allowed}.ghost{background:#323947}
.opp{max-height:300px;overflow:auto;background:#181b22;border-radius:8px;padding:8px;border:1px solid #303642}
.opp label{display:flex;justify-content:space-between;margin:4px 0;color:#dfe4ee;cursor:pointer}
table{width:100%;border-collapse:collapse;font-size:13px;margin-top:8px}td,th{border-bottom:1px solid #303642;padding:7px;text-align:left}
.badge{padding:2px 8px;border-radius:99px;font-size:12px}.win{background:#1f5b3a}.loss{background:#6b2830}.draw{background:#5a5230}
.muted{color:#8f98a8}.err{color:#ff8080}.ok{color:#6fe3a1}a{color:#7eb3ff}
details{background:#1d2129;border-radius:8px;margin:10px 0;padding:10px 14px}summary{cursor:pointer;font-weight:600}
</style></head><body>
<header><div><strong style="font-size:18px">火力战 · 本地对战平台</strong> <span class="muted">（调试模式 WebUI · 自测成绩不计正式分）</span></div>
<div id="who"></div><div id="budget"></div></header>
<main><div class="card"><h2>发起自测</h2>
<label>交战对手（上半场其他模型的封存 bot）</label><div id="oppsel" style="margin-bottom:6px">
<button class="ghost" onclick="selAll(true)">全选</button> <button class="ghost" onclick="selAll(false)">清空</button></div>
<div class="opp" id="opps"></div>
<label>轮次（单局回合数 turns，默认 60）</label><input id="turns" type="number" min="1" max="300" value="60" oninput="calcCost()">
<label>每个对手打几局（默认 2，自动换边；turns 是单局回合数）</label><input id="games" type="number" min="1" max="20" value="2" oninput="calcCost()">
<label>地图</label><select id="map"></select>
<div id="est" class="muted" style="margin:10px 0"></div>
<button id="go" onclick="startMatch()">开始自测（扣自测积分）</button>
<div id="msg" style="margin-top:10px"></div></div>
<div><div class="card"><h2>任务进度</h2><div id="jobs" class="muted">暂无运行中的自测任务</div></div>
<div class="card" style="margin-top:16px"><h2>自测记录与全程结果</h2><div id="runs" class="muted">加载中…</div></div></div></main>
<script>
let ST=null;
async function j(u,opt){const r=await fetch(u,opt);return await r.json();}
function esc(s){return String(s??'').replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));}
async function refresh(){ST=await j('/api/status');document.getElementById('who').innerHTML='<b>'+esc(ST.contestant)+'</b>';
if(ST.budget&&ST.budget.balance!==undefined){let b=ST.budget;document.getElementById('budget').innerHTML=
'<span class="card">上半场第 <b>'+b.half1_rank+'</b> 名（S='+b.half1_s+'）</span> <span class="card">自测积分：剩 <b style="color:#6fe3a1">'+b.balance+'</b> / 共 '+b.allocated+'（已用 '+b.used+'）</span>';}else{document.getElementById('budget').innerHTML='<span class="err">'+esc(ST.budget?.error||'')+'</span>';}
let ops=document.getElementById('opps');let prev=new Set([...document.querySelectorAll('.oppcb:checked')].map(x=>x.value));
ops.innerHTML='';for(const o of (ST.opponents||[])){let ck=prev.size?prev.has(o.id):true;let d=document.createElement('label');
d.innerHTML='<span><input type="checkbox" class="oppcb" value="'+esc(o.id)+'" '+(ck?'checked':'')+' onchange="calcCost()"> '+esc(o.label)+'</span><span class="muted">'+(o.half1_rank?'#'+o.half1_rank:'')+'</span>';ops.appendChild(d);}
let ms=await j('/api/maps');let sel=document.getElementById('map');let cur=sel.value;sel.innerHTML='';
for(const m of ms.maps){let o=document.createElement('option');o.value=m;o.textContent=m;sel.appendChild(o);}if(cur)sel.value=cur;
calcCost();}
function selAll(v){document.querySelectorAll('.oppcb').forEach(x=>x.checked=v);calcCost();}
function calcCost(){if(!ST)return;let n=document.querySelectorAll('.oppcb:checked').length;let t=+document.getElementById('turns').value||0;let g=+document.getElementById('games').value||0;
let unit=Math.max(1,Math.ceil(t/(ST.turns_per_point||5)));document.getElementById('est').textContent=
'计划 '+ (n*g)+' 局，每局预计扣 '+unit+' 积分，最多合计 '+ (n*g*unit)+' 积分（按局原子扣费，不够时停手并返回已完成部分）。';}
async function startMatch(){let ops=[...document.querySelectorAll('.oppcb:checked')].map(x=>x.value);
let body={opponents:ops,turns:+document.getElementById('turns').value,games:+document.getElementById('games').value,maps:[document.getElementById('map').value]};
document.getElementById('go').disabled=true;document.getElementById('msg').innerHTML='<span class="muted">任务已提交…</span>';
let r=await j('/api/match',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
if(!r.ok){document.getElementById('msg').innerHTML='<span class="err">'+esc(r.error)+'</span>';document.getElementById('go').disabled=false;return;}
pollJobs();}
async function pollJobs(){let d=await j('/api/jobs');let el=document.getElementById('jobs');
let running=d.jobs.filter(x=>x.status==='running');
el.innerHTML=running.length?running.map(x=>'<div>⏳ 自测任务 '+esc(x.job_id)+' 运行中（已 '+Math.round((Date.now()/1000)-x.started_at)+' 秒）…</div>').join(''):'当前无运行中任务';
let done=d.jobs.filter(x=>x.status!=='running').slice(-3);for(const x of done){if(x.result){document.getElementById('msg').innerHTML='<span class="'+(x.result.ok?'ok':'err')+'">最近一次任务结束：完成 '+x.result.summary.completed_games+' 局，余额 '+x.result.budget.balance+' 积分</span>';}else if(x.error){document.getElementById('msg').innerHTML='<span class="err">'+esc(x.error)+'</span>';}}
await loadRuns();if(running.length){setTimeout(pollJobs,1500);}else{document.getElementById('go').disabled=false;refresh();}}
async function loadRuns(){let d=await j('/api/runs');let el=document.getElementById('runs');el.innerHTML='';
for(const r of d.runs){let det=document.createElement('details');let s=det.innerHTML='';
det.innerHTML='<summary>'+esc(r.run_id)+' · 完成 '+r.summary.completed_games+' 局 · '+r.summary.wins+'胜'+r.summary.draws+'平'+r.summary.losses+'负'+(r.stopped_reason?' · 提前停止('+esc(r.stopped_reason)+')':'')+'</summary><div class="body">加载中…</div>';
det.addEventListener('toggle',async()=>{if(det.open&&!det.dataset.loaded){let full=await j('/api/run?id='+encodeURIComponent(r.run_id));det.querySelector('.body').innerHTML=renderFull(full);det.dataset.loaded='1';}});
el.appendChild(det);}if(!d.runs.length)el.textContent='还没有自测记录';}
function renderFull(f){if(!f.matches)return '<span class="err">'+esc(f.error)+'</span>';let rows=f.matches.map(m=>{if(!m.ok)return '<tr><td>#'+m.match_index+'</td><td colspan="6" class="err">失败：'+esc(m.failure?.error)+'（已退款）</td></tr>';
let cls=m.result_for_me==='win'?'win':(m.result_for_me==='loss'?'loss':'draw');let fn=m.viewer_html?'<a href="/api/file?path='+encodeURIComponent(m.viewer_html)+'" target="_blank">回放器 HTML</a> · ':'';
return '<tr><td>#'+m.match_index+'</td><td>'+esc(m.map_id)+'</td><td>'+esc(m.opponent)+'</td><td><span class="badge '+cls+'">'+m.result_for_me+'</span> '+esc(m.winner_side)+'</td><td>'+esc(m.verdict)+' / '+esc(m.grade_label)+'</td><td>'+(m.totals?m.totals.blue.toFixed(1)+':'+m.totals.red.toFixed(1):'')+'（剩 '+(m.remaining?m.remaining.blue.toFixed(1)+':'+m.remaining.red.toFixed(1):'')+'）</td><td>'+m.turns_played+' 回合</td><td><a href="/api/file?path='+encodeURIComponent(m.replay_json)+'" target="_blank">replay JSON</a> · '+fn+'<a href="/api/file?path='+encodeURIComponent(m.result_json)+'" target="_blank">result</a></td></tr>';}).join('');
return '<div class="muted">结果文件目录：'+esc(f.files_dir)+' · 回放 JSON 可直接用选手包 arena replay 打开</div><table><tr><th>#</th><th>地图</th><th>对手</th><th>结果</th><th>判定</th><th>总分(蓝:红)/剩余战力</th><th>回合</th><th>文件</th></tr>'+rows+'</table>';}
loadRuns();refresh();setInterval(()=>{if(![...document.querySelectorAll('details')].some(d=>d.open))refresh();},5000);
</script></body></html>
"""


class DebugHTTPServer(ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self, addr, platform: SelftestPlatform):
        self.platform = platform
        self.jobs: dict[str, dict] = {}
        self.jobs_lock = threading.Lock()
        super().__init__(addr, DebugHandler)


class DebugHandler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):  # 保持安静，避免污染 stdout
        return

    def _send_json(self, obj: Any, status: int = 200):
        data = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def _query(self) -> dict:
        u = urllib.parse.urlparse(self.path)
        return {k: v[0] for k, v in urllib.parse.parse_qs(u.query).items()}

    def do_GET(self):  # noqa: N802
        path = urllib.parse.urlparse(self.path).path
        p: SelftestPlatform = self.server.platform
        try:
            if path == "/" or path == "/index.html":
                data = HTML_PAGE.encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
                return
            if path == "/api/status":
                st = p.status_dict()
                st["turns_per_point"] = int(p.scfg.get("turns_per_point", 5))
                self._send_json(st)
                return
            if path == "/api/opponents":
                self._send_json({"ok": True, "opponents": p.opponents()})
                return
            if path == "/api/maps":
                pool = [m for m in competition_map_pool(p.engine_dir)
                        if (p.maps_dir / (m + ".json")).is_file()]
                if not pool:
                    pool = sorted(x.stem for x in p.maps_dir.glob("*.json"))
                self._send_json({"ok": True, "maps": pool})
                return
            if path == "/api/runs":
                runs = []
                root = p.results_root
                if root.is_dir():
                    files = sorted(root.glob("*/results.json"),
                                   key=lambda x: x.stat().st_mtime, reverse=True)[:30]
                    for f in files:
                        try:
                            d = tstore.read_json(f)
                            runs.append({"run_id": d["run_id"], "summary": d["summary"],
                                         "stopped_reason": d.get("stopped_reason")})
                        except Exception:  # noqa: BLE001
                            pass
                self._send_json({"ok": True, "runs": runs})
                return
            if path == "/api/run":
                rid = self._query().get("id", "")
                if not rid or any(c not in "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_" for c in rid):
                    self._send_json({"ok": False, "error": "非法 run_id"}, 400)
                    return
                f = (p.results_root / rid / "results.json").resolve()
                if not f.is_file() or not self._in_root(f, p.results_root):
                    self._send_json({"ok": False, "error": "记录不存在"}, 404)
                    return
                self._send_json(tstore.read_json(f))
                return
            if path == "/api/jobs":
                with self.server.jobs_lock:
                    jobs = [dict(v) for v in self.server.jobs.values()]
                jobs.sort(key=lambda x: x["started_at"])
                self._send_json({"ok": True, "jobs": jobs})
                return
            if path == "/api/file":
                f = Path(self._query().get("path", "")).resolve()
                if not self._in_root(f, p.results_root) or not f.is_file() or f.suffix not in (".json", ".html"):
                    self._send_json({"ok": False, "error": "文件不在自测结果目录内，拒绝访问"}, 403)
                    return
                data = f.read_bytes()
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8" if f.suffix == ".html" else "application/json; charset=utf-8")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
                return
            self._send_json({"ok": False, "error": "not found"}, 404)
        except Exception as e:  # noqa: BLE001
            self._send_json({"ok": False, "error": str(e)}, 500)

    def do_POST(self):  # noqa: N802
        path = urllib.parse.urlparse(self.path).path
        if path != "/api/match":
            self._send_json({"ok": False, "error": "not found"}, 404)
            return
        p: SelftestPlatform = self.server.platform
        try:
            length = int(self.headers.get("Content-Length") or 0)
            body = json.loads(self.rfile.read(length) or b"{}")
            sync = self._query().get("sync") == "1"
            with self.server.jobs_lock:
                if any(v["status"] == "running" for v in self.server.jobs.values()):
                    self._send_json({"ok": False, "error": "已有自测任务正在运行，请等它结束后再发"}, 409)
                    return
                job_id = uuid.uuid4().hex[:12]
                job = {"job_id": job_id, "status": "running", "started_at": time.time(),
                       "result": None, "error": None}
                self.server.jobs[job_id] = job

            def work():
                try:
                    rep, code = p.run(body.get("opponents"), int(body.get("turns", 60)),
                                      int(body.get("games", 2)), body.get("maps"),
                                      html=True, on_progress=lambda _s: None)
                    job["result"] = rep
                    job["exit_code"] = code
                    job["status"] = "done"
                except Exception as e:  # noqa: BLE001
                    job["error"] = str(e)
                    job["status"] = "error"

            if sync:
                work()
                self._send_json({"ok": job["result"]["ok"] if job["result"] else False,
                                 "job": job, "result": job["result"]},
                                200 if job["status"] == "done" else 500)
            else:
                threading.Thread(target=work, daemon=True).start()
                self._send_json({"ok": True, "job_id": job_id}, 202)
        except Exception as e:  # noqa: BLE001
            self._send_json({"ok": False, "error": str(e)}, 400)

    @staticmethod
    def _in_root(f: Path, root: Path) -> bool:
        try:
            return f.resolve().is_relative_to(Path(root).resolve())
        except ValueError:
            return False


# ---------------------------------------------------------------- CLI 入口
def load_config_from_args(args) -> dict:
    cfg = {}
    if args.config:
        cfg = json.loads(Path(args.config).read_text(encoding="utf-8"))
    for k, arg_name in (("record_base", "record_base"), ("engine_dir", "engine_dir"),
                        ("contestant", "contestant"), ("ws_path", "ws_path"),
                        ("maps_dir", "maps_dir"), ("results_root", "results_root")):
        v = getattr(args, arg_name, None)
        if v:
            cfg[k] = v
    if not cfg.get("ws_path") and cfg.get("contestant") and cfg.get("root"):
        cfg["ws_path"] = str(Path(cfg["root"]) / cfg["contestant"])
    for req in ("record_base", "contestant", "ws_path", "engine_dir"):
        if not cfg.get(req):
            raise PlatformError("BAD_CONFIG", "平台配置缺少字段 %s（用 --config 或命令行参数提供）" % req)
    return cfg


def build_arg_parser() -> argparse.ArgumentParser:
    ap = argparse.ArgumentParser(
        description="火力战 M7 本地对战平台（自测）。纯 CLI 用 match；调试模式带 webUI 用 serve --debug。",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=(
            "示例：\n"
            "  python platform/platform.py status\n"
            "  python platform/platform.py opponents\n"
            "  python platform/platform.py match --opponent firefight@modelB --turns 60 --games 2\n"
            "  python platform/platform.py match --opponent all --turns 30 --games 2 --html\n"
            "  python platform/platform.py serve --debug --port 0\n"))
    ap.add_argument("--config", help="平台配置 JSON（选手包 platform/platform-config.json 会自动传入）")
    ap.add_argument("--record-base")
    ap.add_argument("--engine-dir")
    ap.add_argument("--maps-dir")
    ap.add_argument("--results-root")
    ap.add_argument("--contestant")
    ap.add_argument("--ws-path")
    sub = ap.add_subparsers(dest="cmd")

    sub.add_parser("status", help="查看自测积分余额、费率与参赛身份")
    sub.add_parser("opponents", help="列出可挑战的对手（上半场其他模型的冻结 bot）")

    mp = sub.add_parser("match", help="纯 CLI 自测一场比赛/多场比赛，stdout 只输出完整结果 JSON")
    mp.add_argument("--opponent", action="append", dest="opponents",
                    help="对手 ID（可重复或用逗号分隔；all 表示全部其他上半场模型）")
    mp.add_argument("--turns", type=int, required=True, help="轮次 = 单局回合数（turns）")
    mp.add_argument("--games", type=int, default=None, help="每个对手打几局（默认 2，自动奇偶换边）")
    mp.add_argument("--map", "--maps", action="append", dest="maps", help="地图 ID（可多次；默认比赛图池第 1 张）")
    mp.add_argument("--seed", type=int, default=None, help="基础随机种子（可选）")
    mp.add_argument("--html", action="store_true", help="同时生成可用浏览器打开的回放 HTML")

    sp = sub.add_parser("serve", help="启动本地 WebUI（必须显式加 --debug）")
    sp.add_argument("--debug", action="store_true", help="确认进入调试模式（只有调试模式才启动 WebUI）")
    sp.add_argument("--host", default="127.0.0.1", help="监听地址，只允许 127.0.0.1")
    sp.add_argument("--port", type=int, default=0, help="端口，0 表示自动分配空闲端口")
    return ap


def main(argv: list[str] | None = None) -> int:
    ap = build_arg_parser()
    args = ap.parse_args(argv)
    if not args.cmd:
        ap.print_help()
        return 0
    try:
        cfg = load_config_from_args(args)
        plat = SelftestPlatform(cfg)
        if args.cmd == "status":
            print(json.dumps(plat.status_dict(), ensure_ascii=False, indent=2))
            return EXIT_OK
        if args.cmd == "opponents":
            print(json.dumps({"ok": True, "contestant": plat.contestant, "opponents": plat.opponents()},
                             ensure_ascii=False, indent=2))
            return EXIT_OK
        if args.cmd == "match":
            games = args.games if args.games is not None else int(plat.scfg.get("default_games", 2))
            rep, code = plat.run(args.opponents, args.turns, games, args.maps, args.seed, args.html)
            print(json.dumps(rep, ensure_ascii=False))
            return code
        if args.cmd == "serve":
            if not args.debug:
                raise PlatformError("DEBUG_REQUIRED",
                                    "WebUI 只在调试模式下提供：请加 --debug。正式/自测比赛请用纯 CLI `match` 子命令。")
            if args.host not in ("127.0.0.1", "localhost"):
                raise PlatformError("BIND_FORBIDDEN", "为防止其他模型消耗你的自测积分，平台只允许监听 127.0.0.1。")
            # 提前确认上半场榜已冻结、积分可分配，报错清晰
            plat.budget()
            httpd = DebugHTTPServer((args.host, args.port), plat)
            url = "http://127.0.0.1:%d/" % httpd.server_address[1]
            print(json.dumps({"ok": True, "debug": True, "url": url, "contestant": plat.contestant},
                             ensure_ascii=False), flush=True)
            try:
                httpd.serve_forever(poll_interval=0.5)
            except KeyboardInterrupt:
                pass
            finally:
                httpd.server_close()
            return EXIT_OK
    except PlatformError as e:
        out = {"ok": False, "error_code": e.code, "error": str(e)}
        print(json.dumps(out, ensure_ascii=False), flush=True)
        return EXIT_ERROR
    return EXIT_ERROR


if __name__ == "__main__":
    sys.exit(main())
