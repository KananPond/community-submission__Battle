# -*- coding: utf-8 -*-
"""arena judge / arena preflight 统一适配层：正式赛、自测与自检共用同一判罚口径。"""

from __future__ import annotations

import json
import tempfile
from pathlib import Path
from typing import Any

import tournament_store as tstore
from procutil import run_process_tree


def judge_report_path(spec: dict) -> Path:
    if spec.get("report_json"):
        return Path(spec["report_json"])
    return Path(str(spec["result_json"]) + ".judge.json")


def build_judge_argv(arena_bin: str | Path, maps_dir: str | Path, spec: dict,
                     report_path: str | Path | None = None) -> list[str]:
    rp = str(report_path or judge_report_path(spec))
    argv = [
        str(arena_bin), "judge", "--map", spec["map_id"], "--map-dir", str(maps_dir),
        "--seed", str(int(spec["seed"])), "--turns", str(int(spec["turns"])),
        "--blue", spec.get("blue_country", "CN"), "--red", spec.get("red_country", "RU"),
        "--blue-name", spec["blue"], "--red-name", spec["red"],
        "--record", spec["replay_json"], "--report", rp, "--result-json", spec["result_json"],
    ]
    if spec.get("blue_bot"):
        argv += ["--bot-blue", str(spec["blue_bot"])]
        if spec.get("blue_level"):
            argv += ["--blue-level", spec["blue_level"]]
        if spec.get("blue_orbat"):
            argv += ["--orbat-blue", str(spec["blue_orbat"])]
    else:
        argv += ["--blue-level", spec.get("blue_level") or "medium"]
    if spec.get("red_bot"):
        argv += ["--bot-red", str(spec["red_bot"])]
        if spec.get("red_level"):
            argv += ["--red-level", spec["red_level"]]
        if spec.get("red_orbat"):
            argv += ["--orbat-red", str(spec["red_orbat"])]
    else:
        argv += ["--red-level", spec.get("red_level") or "medium"]
    # 单方 deployment 即使没指定 bot（例如基线对手）也允许传入，与 arena judge 参数含义一致
    if spec.get("blue_deployment"):
        argv += ["--deployment-blue", str(spec["blue_deployment"])]
    if spec.get("red_deployment"):
        argv += ["--deployment-red", str(spec["red_deployment"])]
    if spec.get("turn_timeout"):
        argv += ["--turn-timeout", str(spec["turn_timeout"])]
    if spec.get("max_violations"):
        argv += ["--max-violations", str(int(spec["max_violations"]))]
    if spec.get("judge_rerun") is False:
        argv += ["--no-rerun"]
    return argv


def run_judge_process(arena_bin: str | Path, engine_dir: str | Path, maps_dir: str | Path,
                      spec: dict, timeout: float, log_path: str | Path,
                      proc_box: dict | None = None, cancel: dict | None = None) -> dict[str, Any]:
    rp = Path(spec["result_json"])
    vp = Path(spec["replay_json"])
    jp = judge_report_path(spec)
    for p in (rp, vp, jp):
        if p.exists():
            p.unlink()  # 防上次残留结果被当成新结果
    argv = build_judge_argv(arena_bin, maps_dir, spec, jp)
    Path(log_path).parent.mkdir(parents=True, exist_ok=True)
    code, timed_out, cancelled, tail = run_process_tree(
        argv, timeout, cwd=str(engine_dir), log_path=str(log_path), cancel=cancel, proc_box=proc_box,
    )
    try:
        body = Path(log_path).read_text(encoding="utf-8", errors="replace")
        Path(log_path).write_text("COMMAND: " + " ".join(argv) + "\n\n" + body, encoding="utf-8")
    except OSError:
        pass
    if cancelled:
        return {"ok": False, "cancelled": True, "error": "用户中止", "log_path": str(log_path)}
    if timed_out:
        return {"ok": False, "error": f"arena judge 超过墙钟上限 {int(timeout)}s 已整树终止，日志 {log_path}",
                "log_path": str(log_path)}
    return parse_judge_outputs(spec, jp, code, tail, str(log_path))


def parse_judge_outputs(spec: dict, report_path: Path, code: int, tail: str, log_path: str) -> dict[str, Any]:
    report = None
    if report_path.is_file():
        try:
            report = tstore.read_json(report_path)
        except Exception as e:  # noqa: BLE001
            return {"ok": False, "error": f"裁判报告解析失败：{e}", "log_path": log_path}
    if report is not None:
        final = report.get("final") or {}
        winner = final.get("winner")
        if winner not in ("blue", "red", "draw"):
            verdict = final.get("verdict") or report.get("rerun", {}).get("verdict") or "J-VOID"
            return {
                "ok": False, "void": True, "verdict": verdict,
                "reason": final.get("reason") or "双方判罚或引擎复核异常，需重赛",
                "error": f"对局裁定重赛（{verdict}）：{final.get('reason', '')}",
                "report": report, "report_path": str(report_path), "log_path": log_path,
            }
    rp, vp = Path(spec["result_json"]), Path(spec["replay_json"])
    if code != 0 or not rp.is_file() or not vp.is_file():
        return {"ok": False, "error": f"arena judge 退出码 {code} 或结果文件缺失：{tail[-1200:]}",
                "log_path": log_path, "report": report}
    try:
        mr = tstore.read_json(rp)
        rf = tstore.read_json(vp)
    except Exception as e:  # noqa: BLE001
        return {"ok": False, "error": f"结果或回放 JSON 读取失败：{e}", "log_path": log_path}

    final = (report or {}).get("final") or {}
    problems = []
    if mr.get("blue") != spec["blue"] or mr.get("red") != spec["red"]:
        problems.append("result-json 的 blue/red 与请求不一致")
    if mr.get("map_id") != spec["map_id"]:
        problems.append("result-json map_id 与请求不一致")
    if report is not None:
        if mr.get("winner") != final.get("winner") or mr.get("verdict") != final.get("verdict"):
            problems.append("result-json 与裁判报告 final 不一致")
        if int(mr.get("seed", -1)) != int(report.get("seed", -2)):
            problems.append("result-json seed 与裁判报告不一致")
        if (report.get("replay_verify") or {}).get("ok") is False:
            problems.append("裁判报告第一跑回放复核未通过")
    if mr.get("winner") not in ("blue", "red", "draw"):
        problems.append(f"非法计分 winner={mr.get('winner')!r}")
    if report is not None and (report.get("engine") or {}).get("winner") and rf.get("outcome"):
        if report["engine"] != rf["outcome"]:
            problems.append("首跑回放 outcome 与裁判报告 engine 不一致")
    if problems:
        return {"ok": False, "error": "；".join(problems), "log_path": log_path, "report": report}
    return {
        "ok": True, "result": mr, "replay": rf, "report": report,
        "report_path": str(report_path), "stdout_tail": tail[-600:], "log_path": log_path,
    }


def run_preflight_cli(arena_bin: str | Path, engine_dir: str | Path, maps_dir: str | Path,
                      bot_exe: str | Path, orbat: str | Path | None = None,
                      deployment: str | Path | None = None, map_pool: str = "d01-demerthin",
                      probe_turns: int = 2, turn_timeout: str = "3s", timeout: float = 300) -> dict[str, Any]:
    with tempfile.TemporaryDirectory(prefix="ff-preflight-") as td:
        out_json = Path(td) / "preflight.json"
        argv = [
            str(arena_bin), "preflight", "--bot", str(bot_exe), "--map-dir", str(maps_dir),
            "--map-pool", map_pool, "--probe-turns", str(int(probe_turns)),
            "--turn-timeout", turn_timeout, "--out", str(out_json),
        ]
        if orbat:
            argv += ["--orbat", str(orbat)]
        if deployment:
            argv += ["--deployment", str(deployment)]
        code, timed_out, cancelled, tail = run_process_tree(argv, timeout, cwd=str(engine_dir))
        rep = None
        if out_json.is_file():
            try:
                rep = json.loads(out_json.read_text(encoding="utf-8"))
            except Exception:  # noqa: BLE001
                rep = None
        if cancelled:
            return {"ok": False, "cancelled": True, "error": "preflight 被取消", "report": rep}
        if timed_out:
            return {"ok": False, "error": f"preflight 超过墙钟上限 {int(timeout)}s", "report": rep}
        if code not in (0, 3):
            return {"ok": False, "error": f"preflight 基础设施/参数异常（退出码 {code}）：{tail[-1200:]}", "report": rep}
        if rep is None:
            return {"ok": False, "error": f"preflight 未产出可解析报告：{tail[-800:]}"}
        ok = code == 0 and bool(rep.get("ok")) and rep.get("verdict") == "ADMIT"
        return {"ok": ok, "code": code, "report": rep,
                "error": "" if ok else "；".join(rep.get("failures") or ["preflight 拒绝准入"]) }
