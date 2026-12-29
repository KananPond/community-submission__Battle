#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""M7 真实端到端验收（会真实调用 Go 编译 arena 与 bot 并跑小回合对局）。

运行：python -X utf8 裁判台/test_m7_e2e.py
验证链路：
  真实选手包铺设 → 两个模型各自独立计时/收卷 → 全员收卷门控 → 单模型上半场切片（只勾 A）→
  再单跑 B 上半场切片自动复用 A-B 对局并出上半场榜 → 自测积分按排名分配 → 下半场发卷 →
  本地对战平台纯 CLI 自选对手与轮次（返回全程结果 + 回放 JSON，且扣自测积分）→
  选手包回放器 `arena replay --in ... --verify --html` 成功加载并确定性复核平台回放 →
  下半场单模型切片出最终加权总分榜 → SQLite + JSON + SHA-256 三保险全量校验通过。
"""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
from pathlib import Path

APP_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(APP_DIR))

import tournament_store as tstore  # noqa: E402
import referee_backend as backend  # noqa: E402

service = backend.service
DESK_PY = APP_DIR / "referee_desk.py"


def main() -> int:
    go_exe = backend.platform_mod.find_go_exe(None)
    with tempfile.TemporaryDirectory(prefix="ff-m7-e2e-") as td:
        root = Path(td) / "contest"
        ids = ["firefight@alpha", "firefight@beta"]
        wss = {}
        print("== 1. 发卷与选手改代码（并为 d01 生成想定自选部署 deployment.json） ==")
        import arena_platform as plat_mod
        arena_pre = plat_mod.ensure_arena_bin(service.ENGINE, root / "match-records", go_exe)
        maps_dir = str(service.ENGINE / "Maps")
        ps = subprocess.run([str(arena_pre), "scenario", "--map", "d01-demerthin", "--map-dir", maps_dir],
                            capture_output=True, text=True, encoding="utf-8", timeout=60)
        sinfo = json.loads(ps.stdout)
        assert sinfo["ok"] and sinfo.get("scenario"), sinfo
        assert sinfo["scenario"]["mode"] == "contested"

        def build_dep_block(side_key):
            us = sinfo["units"][side_key][:4]
            pos_list = [u["pos"] for u in us]
            # 交换前两单位位置，保证自定义部署与引擎默认摆位不同但合法（都在初始区内、无冲突）
            pos_list[0], pos_list[1] = pos_list[1], pos_list[0]
            return {u["orbat_id"]: p for u, p in zip(us, pos_list)}

        dep_doc = {"version": 1, "maps": {
            "d01-demerthin": {"blue": build_dep_block("blue"), "red": build_dep_block("red")}
        }}
        for i, cid in enumerate(ids):
            ws = root / cid
            ws.mkdir(parents=True)
            service.issue(ws, half=1)
            bot_go = ws / "workspace" / "bot" / "main.go"
            src = bot_go.read_text(encoding="utf-8")
            if cid.endswith("alpha"):
                bot_go.write_text(src + "\n// contestant alpha active\n", encoding="utf-8")
            else:
                # beta 写一个消极 bot（每回合空命令），让上半场分出真实名次
                bot_go.write_text(
                    'package main\nimport ("bufio"; "fmt"; "os")\n'
                    'func main(){ r := bufio.NewScanner(os.Stdin); for r.Scan() { fmt.Println(`{"version":2,"orders":[]}`) } }\n',
                    encoding="utf-8")
            wss[cid] = ws
            # 赛前自选部署文件放在包根目录
            (ws / "deployment.json").write_text(json.dumps(dep_doc, ensure_ascii=False, indent=2), encoding="utf-8")
            # 先验证 arena scenario 能校验 deployment.json（red 用蓝块坐标会因不在红区而报错，故仅测对应侧）
            print("  就绪", cid)

        # 验证 arena scenario --deployment-blue 校验合法/非法两种情况
        tmp_blue_dep = Path(td) / "only-blue.json"
        tstore.write_json_atomic(tmp_blue_dep, {"version": 1, "map_id": "d01-demerthin", "deployments": dep_doc["maps"]["d01-demerthin"]["blue"]})
        ok_chk = subprocess.run([str(arena_pre), "scenario", "--map", "d01-demerthin", "--map-dir", maps_dir,
                                 "--deployment-blue", str(tmp_blue_dep)],
                                capture_output=True, text=True, encoding="utf-8", timeout=60)
        assert ok_chk.returncode == 0 and json.loads(ok_chk.stdout)["ok"], ok_chk.stdout[-800:]
        print("  arena scenario --deployment-blue 校验合法通过")

        print("== 2. 门控：只收卷 A，B 未收卷 -> 比赛必须拒绝 ==")
        service.start(wss[ids[0]], half=1)
        service.freeze(wss[ids[0]], half=1)
        cmd = [sys.executable, "-X", "utf8", str(DESK_PY), "--run-half", str(root), "1",
               "--models", "firefight@alpha", "--maps", "1", "--turns", "3", "--scope", "official"]
        # 用 test scope 避免后续正式记录混淆；这里显式测 official 隔离库
        cmd[-1] = "test"
        p = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace")
        assert p.returncode != 0, "B 未收卷时比赛竟成功启动了！\n" + p.stdout[-1500:]
        assert "尚未完成该半场收卷封存" in p.stdout
        print("  门控正确拦截，退出码 =", p.returncode)

        print("== 3. 收齐 B，单选 A 只跑上半场切片 ==")
        service.freeze(wss[ids[1]], half=1)
        rb = root / "match-records"
        store = tstore.Store(rb)
        dest1 = backend.contest_pipeline(
            [(wss[ids[0]], ids[0], "bot/main.go", "")], 1, scope="test", root=root, record_base=rb,
            emit=lambda it: print(" ", it[1] if it[0] == "line" else "EXIT=%s" % it[1]),
            go_exe=go_exe, half=1, turns=6, map_ids=["d01-demerthin"])
        assert dest1 and backend.contest_pipeline.last_exit_code == 0, "A 切片失败"
        assert len(store.active_matches(1)) == 2
        # 验证首帧快照中部署确实生效（蓝方前 4 单位与 deployment.json 一致，其中或bat_id 带 b- 前缀）
        import json as _json
        first_rec = _json.loads(Path(dest1 / "results.jsonl").read_text(encoding="utf-8").splitlines()[0])
        rf = _json.loads(Path(first_rec["replay"]).read_text(encoding="utf-8"))
        init_units = {u["id"]: u["pos"] for u in rf["initial"]["units"]}
        exp_blue = dep_doc["maps"]["d01-demerthin"]["blue"]
        matched_custom = 0
        for uid, pos in init_units.items():
            if uid.startswith("b-") and uid[2:] in exp_blue:
                assert pos == exp_blue[uid[2:]], f"自定义部署未生效：{uid} 期望 {exp_blue[uid[2:]]} 实得 {pos}"
                matched_custom += 1
        assert matched_custom == 4, f"蓝方期望匹配 4 个自定义部署单位，实际 {matched_custom}"
        print("  首帧位置校验通过：4 个指定蓝方单位全部按 deployment.json 落位")
        # 2 模型时，A 的切片就是全循环赛，A 跑完即全齐
        assert store.standings_meta(1)["frozen"]
        print("== 4. 单选 B 再跑上半场切片：全部复用 A 已冻结的对局，不重复打 ==")
        dest2 = backend.contest_pipeline(
            [(wss[ids[1]], ids[1], "bot/main.go", "")], 1, scope="test", root=root, record_base=rb,
            emit=lambda it: print(" ", it[1] if it[0] == "line" else "EXIT=%s" % it[1]),
            go_exe=go_exe, half=1, turns=6, map_ids=["d01-demerthin"])
        assert dest2 and backend.contest_pipeline.last_exit_code == 0, "B 切片失败"
        s2 = json.loads((dest2 / "summary.json").read_text(encoding="utf-8"))
        assert s2["new_matches"] == 0 and s2["reused_matches_for_slice"] == 2, (s2["new_matches"], s2["reused_matches_for_slice"])
        assert store.standings_meta(1)["frozen"]
        b_a = store.budget_status(ids[0])
        b_b = store.budget_status(ids[1])
        assert b_a["allocated"] >= b_b["allocated"]
        print("  上半场榜冻结（S A=%s B=%s），自测积分分配：" % (store.standings(1)[0]["s"], store.standings(1)[1]["s"]),
              b_a["allocated"], b_b["allocated"])

        print("== 5. 下发下半场卷（含排名、平台配置、自测积分） ==")
        issued = backend.issue_half2_all(root, rb, "test", go_exe=go_exe)
        assert len(issued) == 2
        arena_bin = store.record_base / "bin" / ("arena.exe" if __import__("os").name == "nt" else "arena")

        print("== 6. 平台纯 CLI 自测：指定对手与轮次 turns=4，games=2 ==")
        plat_cmd_file = wss[ids[0]] / "workspace" / "对战平台.cmd"
        assert plat_cmd_file.is_file()
        wrapper = wss[ids[0]] / "workspace" / "platform" / "platform.py"
        if __import__("os").name != "nt":
            platform_sh = wss[ids[0]] / "workspace" / "对战平台.sh"
            assert platform_sh.is_file() and b"\r" not in platform_sh.read_bytes()
            import os as _os
            assert _os.access(platform_sh, _os.X_OK), "对战平台.sh 缺少可执行权限"
            platform_cmd = [str(platform_sh)]
        else:
            platform_cmd = [sys.executable, "-X", "utf8", str(wrapper)]
        p_self = subprocess.run(
            platform_cmd + ["match", "--opponent", ids[1], "--turns", "4", "--games", "2", "--map", "d01-demerthin", "--html"],
            capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=300)
        assert p_self.returncode == 0, "自测 CLI 失败：\n" + p_self.stdout[-1000:] + "\n" + p_self.stderr[-1500:]
        report = json.loads(p_self.stdout)  # stdout 必须是单个合法 JSON
        assert report["ok"] and report["summary"]["completed_games"] == 2
        assert report["cost_charged_points"] == 2 * 1  # ceil(4/5)=1 积分/局，共 2 积分
        assert report["budget"]["balance"] == report["budget"]["allocated"] - 2
        m0 = report["matches"][0]
        assert len(m0["turn_summaries"]) == 4  # 4 回合逐回合摘要都在
        print("  自测完成：wins=%s 扣费=%d 余额=%d" % (report["summary"]["wins"], report["cost_charged_points"], report["budget"]["balance"]))

        print("== 7. 选手包回放器读取自测回放 JSON 并确定性复核（自测同样传 deployment.json） ==")
        # 同时验证自测对局里候选方的首帧也应用了 deployment.json
        pv_first = subprocess.run([str(arena_bin), "replay", "--in", report["matches"][0]["replay_json"], "--no-html"],
                                  cwd=str(service.ENGINE), capture_output=True, text=True, encoding="utf-8")
        assert pv_first.returncode == 0, pv_first.stderr
        rf_self = json.loads(Path(report["matches"][0]["replay_json"]).read_text(encoding="utf-8"))
        self_blue_pos = {u["id"][2:]: u["pos"] for u in rf_self["initial"]["units"] if u["id"].startswith("b-")}
        hit = sum(1 for k, v in exp_blue.items() if self_blue_pos.get(k) == v)
        actual_b = {k: self_blue_pos.get(k) for k in exp_blue}
        assert hit == 4, f"自测候选蓝方自定义部署未生效：hit={hit}, exp={exp_blue}, actual={actual_b}"
        print("  自测回放首帧同样应用了自定义 deployment.json")
        for m in report["matches"]:
            replay_json = m["replay_json"]
            html_out = str(Path(replay_json).with_name(Path(replay_json).stem + "-check.html"))
            pv = subprocess.run([str(arena_bin), "replay", "--in", replay_json,
                                 "--html", html_out, "--verify"],
                                cwd=str(service.ENGINE), capture_output=True, text=True,
                                encoding="utf-8", errors="replace", timeout=120)
            assert pv.returncode == 0, "回放器 verify 失败：\n" + pv.stdout + pv.stderr
            assert Path(html_out).is_file() and Path(html_out).stat().st_size > 10000
        print("  arena replay --verify 两局全部通过，HTML 回放页已生成")

        print("== 8. 下半场修改代码、收卷并跑下半场切片 ==")
        for i, ws in enumerate(wss.values()):
            f = ws / "workspace" / "bot" / "main.go"
            f.write_text(f.read_text(encoding="utf-8") + "// half2 tweak %d\n" % i, encoding="utf-8")
            service.freeze(ws, half=2)
        dest3 = backend.contest_pipeline(
            [(wss[ids[0]], ids[0], "bot/main.go", "")], 1, scope="test", root=root, record_base=rb,
            emit=lambda it: print(" ", it[1] if it[0] == "line" else "EXIT=%s" % it[1]),
            go_exe=go_exe, half=2, turns=3, map_ids=["d01-demerthin"], weights=(0.8, 0.2))
        assert dest3 and backend.contest_pipeline.last_exit_code == 0, "下半场切片失败"

        print("== 9. 三保险全量校验 + 裁判台 --verify CLI ==")
        rep = tstore.verify_integrity(rb)
        assert rep["ok"], rep["errors"]
        pv = subprocess.run([sys.executable, "-X", "utf8", str(DESK_PY), "--verify", str(root), "--scope", "test"],
                            capture_output=True, text=True, encoding="utf-8")
        assert pv.returncode == 0, pv.stdout[-800:]
        print("  三保险校验通过：", rep["checked"])

        print("== 10. 统一 preflight 准入与真实崩溃 bot 的 J-FORFEIT / J-VOID ==")
        import judge_runner
        src_dir = service.main_source_dir(wss[ids[0]])[0]
        good_exe = plat_mod.compile_bot_exe(src_dir, tstore.tree_digest(src_dir), Path(td) / "pf-cache", service.ENGINE, go_exe)
        pf = judge_runner.run_preflight_cli(
            arena_bin, service.ENGINE, service.ENGINE / "Maps", good_exe,
            map_pool="d01-demerthin", probe_turns=2, turn_timeout="3s")
        assert pf["ok"], pf
        assert pf["report"]["verdict"] == "ADMIT"

        bad_src = Path(td) / "crash-src"
        bad_src.mkdir()
        (bad_src / "main.go").write_text(
            'package main\nimport "os"\nfunc main(){ os.Exit(7) }\n', encoding="utf-8")
        bad_exe = plat_mod.compile_bot_exe(bad_src, tstore.tree_digest(bad_src), Path(td) / "pf-cache", service.ENGINE, go_exe)
        pf_bad = judge_runner.run_preflight_cli(
            arena_bin, service.ENGINE, service.ENGINE / "Maps", bad_exe,
            map_pool="d01-demerthin", probe_turns=2, turn_timeout="3s")
        assert not pf_bad["ok"] and pf_bad["report"]["verdict"] == "REJECT", pf_bad

        ctx = {"arena_bin": str(arena_bin), "engine_dir": str(service.ENGINE),
               "maps_dir": str(service.ENGINE / "Maps"), "log_path": str(Path(td) / "crash-official.log"),
               "game_timeout_seconds": 120}
        spec = {"map_id": "d01-demerthin", "seed": 17, "turns": 3, "blue": "badA", "red": "goodB",
                "blue_bot": str(bad_exe), "blue_name": "badA",
                "result_json": str(Path(td) / "crash-r.json"), "replay_json": str(Path(td) / "crash-v.json")}
        leg = backend.run_official_leg(spec, ctx)
        assert leg["ok"] and leg["result"]["winner"] == "red" and leg["result"]["verdict"] == "J-FORFEIT", leg
        spec2 = dict(spec, red_bot=str(bad_exe), red="badB", blue="badA",
                     result_json=str(Path(td) / "void-r.json"), replay_json=str(Path(td) / "void-v.json"))
        vleg = backend.run_official_leg(spec2, dict(ctx, log_path=str(Path(td) / "void.log")))
        assert vleg.get("void") and not Path(spec2["result_json"]).exists(), vleg
        print("  preflight ADMIT/REJECT、崩溃判负 J-FORFEIT 与双方崩溃 J-VOID 全部符合预期")

        if __import__("os").name != "nt":
            print("== 11. Linux/macOS .sh 启动器直接执行与无头 CLI 路径测试 ==")
            import os as _os
            local_sh = wss[ids[0]] / "workspace" / "本地对局.sh"
            assert local_sh.is_file() and b"\r" not in local_sh.read_bytes()
            assert _os.access(local_sh, _os.X_OK)
            # 故意从选手包之外的 cwd 调用，验证路径解析与中文/空格稳健性
            p_local = subprocess.run([str(local_sh)], cwd=td, capture_output=True, text=True, timeout=300)
            assert p_local.returncode == 0, p_local.stdout[-1200:] + p_local.stderr[-1200:]
            pkg = wss[ids[0]] / "workspace"
            assert (pkg / "replays" / "local.json").stat().st_size > 1000
            assert (pkg / "replays" / "local.html").stat().st_size > 10000
            print("  ./本地对局.sh 直接执行成功并生成已验证回放 HTML")

            desk_sh = APP_DIR / "裁判台.sh"
            alias_sh = APP_DIR / "referee-desk.sh"
            env = dict(_os.environ, DISPLAY="")
            for sh in (desk_sh, alias_sh):
                ph = subprocess.run([str(sh), "--help"], cwd=td, env=env, capture_output=True, text=True, timeout=30)
                assert ph.returncode == 0 and "--selfcheck" in ph.stdout, ph.stdout + ph.stderr
                pn = subprocess.run([str(sh)], cwd=td, env=env, capture_output=True, text=True, timeout=30)
                assert pn.returncode == 2 and "Traceback" not in pn.stderr, pn.stdout + pn.stderr
            spaced_root = Path(td) / "linux 测试 根目录"
            pi = subprocess.run([str(desk_sh), "--init", str(spaced_root), "--scope", "test"],
                                cwd=td, env=env, capture_output=True, text=True, timeout=60)
            assert pi.returncode == 0, pi.stdout + pi.stderr
            assert (spaced_root / "tests" / "test-results" / "tournament.sqlite3").is_file()
            print("  裁判台.sh / referee-desk.sh 无头帮助、无 DISPLAY 提示与中文空格路径全部通过")

    print("\nE2E_OK：M7 全链路真实引擎验收通过")
    return 0


if __name__ == "__main__":
    sys.exit(main())
