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
        print("== 1. 发卷与选手改代码 ==")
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
            print("  就绪", cid)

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
        # 只有 2 个模型时，A 的切片就是全循环赛，A 跑完即全齐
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
        p_self = subprocess.run(
            [sys.executable, "-X", "utf8", str(wrapper), "match",
             "--opponent", ids[1], "--turns", "4", "--games", "2", "--map", "d01-demerthin", "--html"],
            capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=300)
        assert p_self.returncode == 0, "自测 CLI 失败：\n" + p_self.stdout[-1000:] + "\n" + p_self.stderr[-1500:]
        report = json.loads(p_self.stdout)  # stdout 必须是单个合法 JSON
        assert report["ok"] and report["summary"]["completed_games"] == 2
        assert report["cost_charged_points"] == 2 * 1  # ceil(4/5)=1 积分/局，共 2 积分
        assert report["budget"]["balance"] == report["budget"]["allocated"] - 2
        m0 = report["matches"][0]
        assert len(m0["turn_summaries"]) == 4  # 4 回合逐回合摘要都在
        print("  自测完成：wins=%s 扣费=%d 余额=%d" % (report["summary"]["wins"], report["cost_charged_points"], report["budget"]["balance"]))

        print("== 7. 选手包回放器读取自测回放 JSON 并确定性复核 ==")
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

    print("\nE2E_OK：M7 全链路真实引擎验收通过")
    return 0


if __name__ == "__main__":
    sys.exit(main())
