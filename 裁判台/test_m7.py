#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""M7 单元测试（标准库 unittest，零第三方依赖，秒级完成，不调用真实 Go 编译）。

运行：python -X utf8 裁判台/test_m7.py -v
真实引擎 + 回放器端到端见 test_m7_e2e.py。
"""

from __future__ import annotations

import json
import os
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from unittest import mock

APP_DIR = Path(__file__).resolve().parent
if str(APP_DIR) not in sys.path:
    sys.path.insert(0, str(APP_DIR))

import tournament_store as tstore  # noqa: E402
import arena_platform as plat_mod  # noqa: E402
import referee_backend as backend  # noqa: E402
import referee_desk as desk  # noqa: E402

service = backend.service


def make_bot_go(tag: str) -> str:
    return (
        "// %s\npackage main\nimport (\"bufio\"; \"fmt\"; \"os\")\n"
        "func main() { s := bufio.NewScanner(os.Stdin); for s.Scan() { fmt.Println(`{\"version\":2,\"orders\":[]}`) } }\n"
        % tag
    )


def write_candidate(ws: Path, tag: str) -> Path:
    f = ws / "workspace" / "bot" / "main.go"
    f.parent.mkdir(parents=True, exist_ok=True)
    f.write_text(make_bot_go(tag), encoding="utf-8")
    return f


class FakeOfficialRunner:
    """纯内存生成合法 MatchRecord JSON + 假回放 JSON，按 strength 表决定胜负。"""

    def __init__(self, strength: dict[str, float]):
        self.strength = strength
        self.calls: list[dict] = []

    def __call__(self, spec: dict, ctx: dict) -> dict:
        self.calls.append(spec)
        sb = self.strength.get(spec["blue"], 0.5)
        sr = self.strength.get(spec["red"], 0.5)
        winner = "blue" if sb > sr else ("red" if sr > sb else "draw")
        Path(ctx["log_path"]).write_text("fake arena log\n", encoding="utf-8")
        mr = {"version": 1, "map_id": spec["map_id"], "seed": spec["seed"],
              "blue": spec["blue"], "red": spec["red"], "winner": winner, "verdict": "score",
              "grade_code": "marginal", "grade_label": "惨胜",
              "remaining": {"blue": round(sb * 20, 2), "red": round(sr * 20, 2)},
              "totals": {"blue": round(sb * 50, 2), "red": round(sr * 50, 2)},
              "turns": spec["turns"], "finished": False, "replay": spec["replay_json"]}
        tstore.write_json_atomic(spec["result_json"], mr)
        rf = {"format_version": 1, "protocol_version": 2, "engine": "fake",
              "outcome": {"winner": winner, "turns": spec["turns"]}, "turns": []}
        tstore.write_json_atomic(spec["replay_json"], rf)
        return {"ok": True, "result": mr}


def fake_bot_builder(source_dir, tree_sha, cache_root, engine_dir, go_exe=None):
    cache_root = Path(cache_root) / tree_sha[:12]
    cache_root.mkdir(parents=True, exist_ok=True)
    p = cache_root / "bot.exe"
    p.write_bytes(b"MZ-fake")
    return p


class M7MathTests(unittest.TestCase):
    def test_series_s_and_weighted_total(self):
        # 3 模型 1 图：A 胜 B、A 胜 C、B 胜 C（每个对局对换边打 2 局同胜者）
        recs = []
        winner_pair = {("A", "B"): "A", ("B", "A"): "A", ("A", "C"): "A", ("C", "A"): "A",
                       ("B", "C"): "B", ("C", "B"): "B"}
        for (blue, red), w in winner_pair.items():
            winner_side = "blue" if w == blue else "red"
            recs.append({"map_id": "m1", "seed": 7, "blue": blue, "red": red, "winner": winner_side,
                         "remaining": {"blue": 10, "red": 5}, "verdict": "score", "turns": 60})
        st = tstore.half_scores_from_records(recs, ["A", "B", "C"])
        self.assertEqual(st["A"]["s"], 1.0)
        self.assertEqual(st["B"]["s"], 0.5)
        self.assertEqual(st["C"]["s"], 0.0)
        ranked = tstore.rank_half_scores(st)
        self.assertEqual([r["contestant"] for r in ranked], ["A", "B", "C"])
        self.assertEqual([r["rank"] for r in ranked], [1, 2, 3])

        tot = tstore.compute_total_score(0.5, 0.75, 0.8, 0.2)
        self.assertAlmostEqual(tot["delta"], 0.25)
        self.assertAlmostEqual(tot["total"], 0.8 * 0.75 + 0.2 * 0.25)
        # 退步情况：D 为负会扣分
        tot_down = tstore.compute_total_score(0.8, 0.6, 0.8, 0.2)
        self.assertLess(tot_down["delta"], 0)
        self.assertAlmostEqual(tot_down["total"], 0.8 * 0.6 + 0.2 * (-0.2))

        alloc = tstore.allocate_selftest_points(ranked, 2400, 1200)
        self.assertEqual(alloc["A"]["allocated"], 2400)
        self.assertEqual(alloc["C"]["allocated"], 1200)
        self.assertGreater(alloc["A"]["allocated"], alloc["B"]["allocated"])
        single = tstore.allocate_selftest_points([{"contestant": "A", "rank": 1, "s": 1}], 2400, 1200)
        self.assertEqual(single["A"]["allocated"], 2400)

    def test_desk_glicko_and_series(self):
        players = {"A": {"rating": 1500, "rd": 350, "vol": 0.06}, "B": {"rating": 1500, "rd": 350, "vol": 0.06}}
        games = [{"a": "A", "b": "B", "score_a": 1}, {"a": "A", "b": "B", "score_a": 1}]
        desk.glicko2_update_period(players, games, 0.5)
        self.assertGreater(players["A"]["rating"], 1500)
        self.assertLess(players["B"]["rating"], 1500)
        self.assertLess(players["A"]["rd"], 350)

        matches = [
            {"map_id": "m1", "seed": 1, "blue": "A", "red": "B", "winner": "blue",
             "remaining": {"blue": 12, "red": 5}, "verdict": "score"},
            {"map_id": "m1", "seed": 1, "blue": "B", "red": "A", "winner": "draw",
             "remaining": {"blue": 6, "red": 7}, "verdict": "score"},
        ]
        s = desk.series_outcome(matches, "A", "B", "m1")
        # A 累计胜分 1.5 vs B 1.5 -> 剩余战力 A 19 vs B 11 -> A 小系列胜
        self.assertEqual(s["winner"], "A")
        self.assertTrue(s["complete"])


class HalfServiceTests(unittest.TestCase):
    def test_deployment_json_freeze_and_extraction(self):
        with tempfile.TemporaryDirectory() as td:
            ws = Path(td) / "firefight@A"
            ws.mkdir()
            service.issue(ws, 1)
            write_candidate(ws, "vA")
            dep = {"version": 1, "maps": {"m1": {"blue": {"u1": [5, 6], "u2": [7, 8]}}, "m2": {"blue": {"u1": [2, 3]}}}}
            (ws / "deployment.json").write_text(json.dumps(dep), encoding="utf-8")
            f = service.freeze(ws, half=1)
            self.assertIsNotNone(f.get("deployment_sha256"))
            self.assertTrue((Path(f["code_dir"]) / "deployment.json").is_file())
            # 树哈希不含篡改：改快照文件树哈希立即变化
            # 提取 m1 blue
            out1 = Path(td) / "d1.json"
            w1 = tstore.write_side_deployment_json(Path(f["code_dir"]) / "deployment.json", "m1", "blue", out1)
            self.assertIsNotNone(w1)
            self.assertEqual(json.loads(out1.read_text(encoding="utf-8"))["deployments"], {"u1": [5, 6], "u2": [7, 8]})
            # 不适用的地图返回 None（引擎走默认摆位）
            self.assertIsNone(tstore.write_side_deployment_json(
                Path(f["code_dir"]) / "deployment.json", "m3", "blue", Path(td) / "d3.json"))

    def test_issue_timers_and_half_freezes_independent(self):
        with tempfile.TemporaryDirectory() as td:
            ws = Path(td) / "firefight@alpha"
            ws.mkdir(parents=True)
            service.issue(ws, 1)
            self.assertTrue(service.check_package(ws)["ready"])
            write_candidate(ws, "alpha-v1")
            service.start(ws, half=1, target_min=10, limit_min=20)
            self.assertEqual(service.status(ws, 1)["state"], "进行中")
            service.pause(ws, half=1)
            self.assertEqual(service.status(ws, 1)["state"], "已暂停")
            service.resume(ws, half=1)
            f1 = service.freeze(ws, half=1)
            self.assertTrue(f1["accepted"])
            self.assertTrue((ws / "submissions" / "half1" / "src" / "main.go").is_file())
            # 冻结后不能重新开上半场计时
            with self.assertRaises(service.NotReady):
                service.start(ws, half=1)
            # 上半场冻结后可以开下半场计时，且与上半场互不覆盖
            service.start(ws, half=2)
            self.assertEqual(service.status(ws, 2)["state"], "进行中")
            self.assertEqual(service.status(ws, 1)["state"], "已收卷")
            write_candidate(ws, "alpha-v2")
            f2 = service.freeze(ws, half=2)
            self.assertNotEqual(f1["tree_sha256"], f2["tree_sha256"])
            self.assertEqual(service.half_freeze_info(ws, 1)["tree_sha256"], f1["tree_sha256"])
            # 半场 2 未冻结上半场的工作区发下半场卷会报 NotReady
            ws2 = Path(td) / "firefight@beta"
            ws2.mkdir()
            with self.assertRaises(service.NotReady):
                service.issue(ws2, 2)


class TournamentPipelineTests(unittest.TestCase):
    def _setup_models(self, root: Path, ids=("firefight@A", "firefight@B", "firefight@C")):
        out = {}
        for cid in ids:
            ws = root / cid
            ws.mkdir(parents=True, exist_ok=True)
            service.issue(ws, 1)
            write_candidate(ws, cid)
            service.freeze(ws, half=1)
            out[cid] = ws
        return out

    def test_all_done_gate_and_slice_equivalence_and_tamper(self):
        strength = {"firefight@A": 0.9, "firefight@B": 0.6, "firefight@C": 0.2}
        with tempfile.TemporaryDirectory() as td:
            root = Path(td) / "contest"
            wss = self._setup_models(root)
            # 把 C 的收卷删掉，制造「还有选手没做完」
            import shutil
            shutil.rmtree(wss["firefight@C"] / "submissions" / "half1")
            rec_c = service.load(wss["firefight@C"])
            rec_c["halves"]["1"].pop("frozen", None)
            service.save(wss["firefight@C"], rec_c)

            rb = root / "match-records"
            picked_a = [(wss["firefight@A"], "firefight@A", "bot/main.go", "")]
            logs = []
            emit = lambda item: logs.append(item[1] if item[0] == "line" else "EXIT=%s" % item[1])
            out = backend.contest_pipeline(
                picked_a, 1, scope="test", root=root, record_base=rb, emit=emit,
                half=1, turns=12, map_ids=["c01-burghaun"], runner=FakeOfficialRunner(strength),
                bot_builder=fake_bot_builder, arena_builder=lambda: Path("/fake/arena.exe"))
            self.assertIsNone(out)
            self.assertEqual(backend.contest_pipeline.last_exit_code, 1)
            self.assertTrue(any("尚未完成该半场收卷封存" in str(x) for x in logs))
            self.assertEqual(len(tstore.Store(rb).active_matches(1)), 0)

            # 收齐 C -> 单跑 A 上半场切片
            service.freeze(wss["firefight@C"], half=1)
            fr = FakeOfficialRunner(strength)
            kw = dict(scope="test", root=root, record_base=rb, emit=None, half=1, turns=12,
                      map_ids=["c01-burghaun"], runner=fr, bot_builder=fake_bot_builder,
                      arena_builder=lambda: Path("/fake/arena.exe"))
            dest_a = backend.contest_pipeline(picked_a, 1, **kw)
            self.assertIsNotNone(dest_a)
            self.assertEqual(len(fr.calls), 4)  # A vs B, A vs C 各换边两局
            meta1 = tstore.Store(rb).standings_meta(1)
            self.assertFalse(meta1["frozen"])  # B-C 还没打，全榜未冻结

            # 再单独跑 B（只补 B-C 的 2 局，B-A 的 2 局直接复用冻结结果）
            picked_b = [(wss["firefight@B"], "firefight@B", "bot/main.go", "")]
            fr2 = FakeOfficialRunner(strength)
            kw["runner"] = fr2
            dest_b = backend.contest_pipeline(picked_b, 1, **kw)
            self.assertIsNotNone(dest_b)
            self.assertEqual(len(fr2.calls), 2)
            store = tstore.Store(rb)
            self.assertEqual(len(store.active_matches(1)), 6)
            self.assertTrue(store.standings_meta(1)["frozen"])
            st1 = store.standings(1)
            self.assertEqual(st1[0]["contestant"], "firefight@A")
            self.assertEqual(st1[1]["contestant"], "firefight@B")
            self.assertEqual(st1[2]["contestant"], "firefight@C")
            # 自测积分已按排名分配
            b_a = store.budget_status("firefight@A")
            b_c = store.budget_status("firefight@C")
            self.assertGreater(b_a["allocated"], b_c["allocated"])

            # 等价性：另一个全新目录一次全员跑，得到相同的逻辑对阵和 S
            rb_full = Path(td) / "full" / "match-records"
            all_picked = [(wss[c], c, "bot/main.go", "") for c in sorted(wss)]
            dest_full = backend.contest_pipeline(
                all_picked, 1, scope="official", root=root, record_base=rb_full, half=1,
                turns=12, map_ids=["c01-burghaun"], runner=FakeOfficialRunner(strength),
                bot_builder=fake_bot_builder, arena_builder=lambda: Path("/fake/arena.exe"))
            self.assertIsNotNone(dest_full)
            store_full = tstore.Store(rb_full)
            s_sliced = {r["contestant"]: r["s"] for r in store.standings(1)}
            s_full = {r["contestant"]: r["s"] for r in store_full.standings(1)}
            self.assertEqual(s_sliced, s_full)
            def sig(rows):
                return {(m["map_id"], m["seed"], tuple(sorted((m["blue"], m["red"]))), m["turns"])
                        for m in rows}
            self.assertEqual(sig(store.active_matches(1)), sig(store_full.active_matches(1)))

            # 三保险干净状态校验通过
            rep = tstore.verify_integrity(rb)
            self.assertTrue(rep["ok"], rep["errors"])

            # 篡改一个回放 JSON 文件，三保险立刻报警
            some_replay = Path(store.active_matches(1)[0]["replay_path"])
            some_replay.write_text(some_replay.read_text(encoding="utf-8") + " ", encoding="utf-8")
            rep2 = tstore.verify_integrity(rb)
            self.assertFalse(rep2["ok"])
            self.assertTrue(any("SHA-256" in e for e in rep2["errors"]))

            # 冻结 bot 快照目录被改也会报警
            rep3_rb = rb_full
            snap = Path(store_full.freeze_row("firefight@A", 1)["snapshot_dir"])
            (snap / "main.go").write_text("package main\n// tampered\n", encoding="utf-8")
            rep3 = tstore.verify_integrity(rep3_rb)
            self.assertFalse(rep3["ok"])

    def test_half2_scoring_and_issue_package(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td) / "contest"
            wss = self._setup_models(root, ("firefight@A", "firefight@B"))
            rb = root / "match-records"
            # 上半场 A 胜 B
            s_up_runner = FakeOfficialRunner({"firefight@A": 0.9, "firefight@B": 0.2})
            all_p = [(wss[c], c, "", "") for c in wss]
            backend.contest_pipeline(all_p, 1, scope="test", root=root, record_base=rb,
                                     half=1, turns=6, map_ids=["m1"], runner=s_up_runner,
                                     bot_builder=fake_bot_builder, arena_builder=lambda: Path("/fake/a.exe"))
            self.assertTrue(tstore.Store(rb).standings_meta(1)["frozen"])

            out = backend.issue_half2_all(root, rb, "test", arena_bin=Path("/fake/arena.exe"))
            self.assertEqual(set(out), set(wss))
            for cid, ws in wss.items():
                pkg = ws / "workspace"
                self.assertTrue((pkg / "platform" / "platform-config.json").is_file())
                self.assertTrue((pkg / "对战平台.cmd").is_file())
                self.assertTrue((pkg / "HALF1-RESULT.md").is_file())
                self.assertTrue((pkg / "prompt-half2.md").is_file())

            # 下半场：B 苦练后反胜 A（S下_B=1, S上_B=0 -> D=+1；A S下=0, S上=1 -> D=-1）
            write_candidate(wss["firefight@B"], "B-half2-improved")
            for ws in wss.values():
                service.freeze(ws, half=2)
            s_down_runner = FakeOfficialRunner({"firefight@A": 0.2, "firefight@B": 0.9})
            backend.contest_pipeline(all_p, 1, scope="test", root=root, record_base=rb,
                                     half=2, turns=6, map_ids=["m1"], runner=s_down_runner,
                                     weights=(0.8, 0.2), bot_builder=fake_bot_builder,
                                     arena_builder=lambda: Path("/fake/arena.exe"))
            store = tstore.Store(rb)
            rows = {r["contestant"]: r for r in store.standings(2)}
            self.assertAlmostEqual(rows["firefight@B"]["s_up"], 0.0)
            self.assertAlmostEqual(rows["firefight@B"]["s_down"], 1.0)
            self.assertAlmostEqual(rows["firefight@B"]["delta"], 1.0)
            self.assertAlmostEqual(rows["firefight@B"]["total"], 0.8 * 1.0 + 0.2 * 1.0)
            self.assertAlmostEqual(rows["firefight@A"]["total"], 0.8 * 0.0 + 0.2 * (-1.0))
            self.assertEqual(store.standings(2)[0]["contestant"], "firefight@B")
            self.assertTrue(tstore.verify_integrity(rb)["ok"])


class PlatformTests(unittest.TestCase):
    def _build_env(self):
        td = tempfile.TemporaryDirectory()
        root = Path(td.name)
        rb = root / "match-records"
        store = tstore.Store(rb)
        # 构造两个模型的上半场冻结记录 + 冻结排名
        for cid, tag, rank, s in (("firefight@A", "vA", 1, 1.0), ("firefight@B", "vB", 2, 0.0)):
            ws = root / cid
            ws.mkdir(parents=True, exist_ok=True)
            service.issue(ws, 1)
            write_candidate(ws, tag)
            info = service.freeze(ws, half=1)
            snap = rb / "frozen-bots" / "half1" / cid / info["tree_sha256"][:16]
            import shutil
            shutil.copytree(info["code_dir"], snap)
            store.record_freeze(cid, 1, info["tree_sha256"], None, "CN", snap, "", 1.0)
        store.publish_standings(1, [
            {"contestant": "firefight@A", "rank": 1, "s": 1.0, "series_count": 1},
            {"contestant": "firefight@B", "rank": 2, "s": 0.0, "series_count": 1},
        ], True, "test")
        cfg_a = {"contestant": "firefight@A", "ws_path": str(root / "firefight@A"),
                 "record_base": str(rb), "engine_dir": str(service.ENGINE),
                 "maps_dir": str(service.ENGINE / "Maps"),
                 "results_root": str(root / "firefight@A" / "workspace" / "platform-results"),
                 "go_exe": "go",
                 "selftest_cfg": {"max_points": 2400, "min_points": 1200, "turns_per_point": 5,
                                  "max_turns": 300, "max_games_per_opponent": 20, "max_total_games_per_run": 60}}
        return td, store, cfg_a, root

    @staticmethod
    def fake_platform_runner(spec, timeout):
        # candidate 是 A：固定 blue 胜，检验候选换边后 result_for_me 正确映射为 loss
        winner = "blue"
        mr = {"version": 1, "map_id": spec["map_id"], "seed": spec["seed"],
              "blue": spec["blue"], "red": spec["red"], "winner": winner, "verdict": "score",
              "remaining": {"blue": 20, "red": 5}, "totals": {"blue": 60, "red": 20},
              "turns": spec["turns"], "finished": False}
        rf = {"format_version": 1, "outcome": {"blue": {"total": 60}, "red": {"total": 20}},
              "turns": [{"summary": {"turn": i, "shots": 3, "hits": 1}} for i in range(1, spec["turns"] + 1)]}
        tstore.write_json_atomic(spec["result_json"], mr)
        tstore.write_json_atomic(spec["replay_json"], rf)
        return {"ok": True, "result": mr, "replay": rf}

    def test_budget_deduction_exhaustion_and_full_replay_output(self):
        td, store, cfg, root = self._build_env()
        self.addCleanup(td.cleanup)
        # 给 A 预置 25 积分（幂等，budget() 不会覆盖）
        store.ensure_selftest_budget("firefight@A", 25, 1)
        with mock.patch.object(plat_mod, "compile_bot_exe", return_value=Path("/fake/bot.exe")):
            p = plat_mod.SelftestPlatform(cfg, runner=self.fake_platform_runner, arena_bin=Path("/fake/arena.exe"))
            # 对手只应是其他模型的上半场 bot，不含自己
            self.assertEqual([o["id"] for o in p.opponents()], ["firefight@B"])
            # turns=20 -> 每局 20/5=4 积分；跑 games=3 -> 第 1、2、3... 局扣 4 分，25 分最多跑 6 局（24 分），
            # 这里 games=7 上限 20 允许，跑 6 局后剩 1 分不够第 7 局，优雅停手
            rep, code = p.run(["firefight@B"], turns=20, games=7)
            self.assertEqual(code, 0)
            self.assertTrue(rep["ok"])
            self.assertEqual(rep["summary"]["completed_games"], 6)
            self.assertEqual(rep["stopped_reason"], "BUDGET_EXHAUSTED")
            self.assertEqual(rep["cost_charged_points"], 24)
            self.assertEqual(rep["budget"]["balance"], 1)
            m0 = rep["matches"][0]
            # 返回全程结果：逐回合摘要 + 分项 + 回放 JSON
            self.assertEqual(len(m0["turn_summaries"]), 20)
            self.assertIn("score_breakdown", m0)
            self.assertTrue(Path(m0["replay_json"]).is_file())
            self.assertEqual(m0["result_for_me"], "win")  # 第 1 局候选为蓝
            self.assertEqual(rep["matches"][1]["result_for_me"], "loss")  # 第 2 局换边后候选为红
            # 单局 20 回合只扣 4 分，余额 1 不够下一局 -> 纯拒绝退出码 4 且不扣费
            rep2, code2 = p.run(["firefight@B"], turns=20, games=1)
            self.assertEqual(code2, 4)
            self.assertFalse(rep2["ok"])
            self.assertEqual(rep2["error_code"], "BUDGET_EXHAUSTED")
            self.assertEqual(store.budget_status("firefight@A")["balance"], 1)

            # 非法对手/自打直接拒绝，不扣分
            rep3, code3 = p.run(["firefight@A"], turns=10, games=1)
            self.assertNotEqual(code3, 0)
            self.assertFalse(rep3["ok"])
            # 结果目录落盘与 manifest 校验
            out_dir = Path(rep["files_dir"])
            self.assertTrue((out_dir / "results.json").is_file())
            self.assertTrue((out_dir / "results.jsonl").is_file())
            self.assertTrue((out_dir / "manifest.json").is_file())
            self.assertTrue(tstore.verify_integrity(store.record_base)["ok"])

    def test_debug_webui_api_and_cli_debug_gate(self):
        td, store, cfg, root = self._build_env()
        self.addCleanup(td.cleanup)
        with mock.patch.object(plat_mod, "compile_bot_exe", return_value=Path("/fake/bot.exe")):
            p = plat_mod.SelftestPlatform(cfg, runner=self.fake_platform_runner, arena_bin=Path("/fake/arena.exe"))
            httpd = plat_mod.DebugHTTPServer(("127.0.0.1", 0), p)
            t = threading.Thread(target=httpd.serve_forever, daemon=True)
            t.start()
            self.addCleanup(httpd.server_close)
            self.addCleanup(httpd.shutdown)
            base = "http://127.0.0.1:%d" % httpd.server_address[1]

            html = urllib.request.urlopen(base + "/", timeout=5).read().decode("utf-8")
            self.assertIn("本地对战平台", html)
            st = json.loads(urllib.request.urlopen(base + "/api/status", timeout=5).read().decode("utf-8"))
            self.assertEqual(st["contestant"], "firefight@A")
            self.assertTrue(st["budget"]["allocated"] > 0)

            req = urllib.request.Request(
                base + "/api/match?sync=1", method="POST",
                data=json.dumps({"opponents": ["firefight@B"], "turns": 10, "games": 1}).encode("utf-8"),
                headers={"Content-Type": "application/json"})
            resp = json.loads(urllib.request.urlopen(req, timeout=10).read().decode("utf-8"))
            self.assertTrue(resp["ok"])
            m0 = resp["result"]["matches"][0]
            replay_path = m0["replay_json"]
            got = urllib.request.urlopen(base + "/api/file?path=" + urllib.parse.quote(replay_path), timeout=5).read()
            self.assertEqual(json.loads(got)["format_version"], 1)

            # 目录逃逸读取选手源码 -> 403
            secret = Path(cfg["ws_path"]) / "workspace" / "bot" / "main.go"
            with self.assertRaises(urllib.error.HTTPError) as ctx:
                urllib.request.urlopen(base + "/api/file?path=" + urllib.parse.quote(str(secret)), timeout=5)
            self.assertEqual(ctx.exception.code, 403)

        # 不加 --debug 直接 serve 必须拒绝且不开 WebUI
        cfg_file = Path(td.name) / "cfg.json"
        tstore.write_json_atomic(cfg_file, cfg)
        self.assertEqual(plat_mod.main(["--config", str(cfg_file), "serve"]), plat_mod.EXIT_ERROR)

    def test_cli_match_outputs_pure_json_to_stdout(self):
        td, store, cfg, root = self._build_env()
        self.addCleanup(td.cleanup)
        import io
        from contextlib import redirect_stdout, redirect_stderr
        cfg_file = Path(td.name) / "cfg.json"
        tstore.write_json_atomic(cfg_file, cfg)
        buf_out, buf_err = io.StringIO(), io.StringIO()
        with mock.patch.object(plat_mod, "compile_bot_exe", return_value=Path("/fake/bot.exe")), \
                mock.patch.object(plat_mod, "run_arena_cli", side_effect=lambda a, e, m, spec, t: self.fake_platform_runner(spec, t)):
            # arena_bin 通过 config 传入假路径即可（runner 被 mock 不需要真 arena）
            cfg["arena_bin"] = str(Path(td.name) / "arena-fake.exe")
            tstore.write_json_atomic(cfg_file, cfg)
            with redirect_stdout(buf_out), redirect_stderr(buf_err):
                rc = plat_mod.main(["--config", str(cfg_file), "match",
                                    "--opponent", "firefight@B", "--turns", "12", "--games", "2"])
        self.assertEqual(rc, 0)
        data = json.loads(buf_out.getvalue())  # stdout 必须整体就是合法 JSON
        self.assertTrue(data["ok"])
        self.assertEqual(data["summary"]["completed_games"], 2)
        self.assertEqual(data["mode"], "selftest-pure-cli")
        self.assertIn("自测", buf_err.getvalue())


class EngineeringHardeningTests(unittest.TestCase):
    def test_glicko2_matches_official_vector(self):
        players = {
            "A": {"rating": 1500, "rd": 200, "vol": 0.06},
            "B": {"rating": 1400, "rd": 30, "vol": 0.06},
            "C": {"rating": 1550, "rd": 100, "vol": 0.06},
            "D": {"rating": 1700, "rd": 300, "vol": 0.06},
        }
        games = [{"a": "A", "b": "B", "score_a": 1}, {"a": "A", "b": "C", "score_a": 0},
                 {"a": "A", "b": "D", "score_a": 0}]
        desk.glicko2_update_period(players, games)
        want = {
            "A": (1464.0507, 151.5165, 0.059996),
            "B": (1398.1436, 31.6702, 0.059999),
            "C": (1570.3947, 97.7092, 0.059999),
            "D": (1784.4218, 251.5656, 0.059999),
        }
        for pid, (r, rd, v) in want.items():
            self.assertAlmostEqual(players[pid]["rating"], r, places=3)
            self.assertAlmostEqual(players[pid]["rd"], rd, places=3)
            self.assertAlmostEqual(players[pid]["vol"], v, places=5)

    def test_refund_budget_and_atomic_concurrent_write(self):
        from concurrent.futures import ThreadPoolExecutor
        with tempfile.TemporaryDirectory() as td:
            rb = Path(td) / "records"
            store = tstore.Store(rb)
            store.ensure_selftest_budget("A", 10, 1)
            ok, bal, _ = store.debit_selftest("A", 4, {"g": 1})
            self.assertTrue(ok)
            self.assertEqual(bal, 6)
            store.refund_selftest("A", 4, {"g": 1})
            b = store.budget_status("A")
            self.assertEqual((b["balance"], b["used"], b["refunded"]), (10, 0, 4))
            self.assertTrue(tstore.verify_integrity(rb)["ok"])

            target = rb / "concurrent.json"
            def writer(i):
                tstore.write_json_atomic(target, {"writer": i, "items": list(range(50))})
            with ThreadPoolExecutor(max_workers=8) as ex:
                list(ex.map(writer, range(40)))
            self.assertIn(json.loads(target.read_text(encoding="utf-8"))["writer"], range(40))
            self.assertEqual(list(rb.glob("*.tmp")), [])

    def test_orbat_in_freeze_hash_and_timer_guards(self):
        with tempfile.TemporaryDirectory() as td:
            ws = Path(td) / "firefight@A"
            ws.mkdir()
            service.issue(ws, 1)
            write_candidate(ws, "v1")
            orbat_file = ws / "orbat.json"
            orbat_file.write_text('{"country":"CN","units":[]}', encoding="utf-8")
            service.start(ws, 1, target_min=10, limit_min=30)
            with self.assertRaises(service.NotReady):
                service.start(ws, 1, target_min=10, limit_min=30)
            f1 = service.freeze(ws, 1)
            self.assertTrue((Path(f1["code_dir"]) / "orbat.json").is_file())
            t1 = f1["tree_sha256"]
            store = tstore.Store(Path(td) / "records")
            snap = backend.snapshot_and_register_freeze(store, "firefight@A", ws, 1)
            self.assertIsNotNone(snap["orbat"])
            self.assertTrue(Path(snap["orbat"]).is_file())
            with self.assertRaises(service.NotReady):
                service.freeze(ws, 1)

            service.reset_half_timer(ws, 1)
            self.assertIsNone(service.half_freeze_info(ws, 1))
            orbat_file.write_text('{"country":"RU","units":[]}', encoding="utf-8")
            service.start(ws, 1, target_min=10, limit_min=30)
            time.sleep(0.05)
            f2 = service.freeze(ws, 1)
            self.assertNotEqual(t1, f2["tree_sha256"], "修改 orbat 必须改变冻结树哈希")
            t = service.elapsed_seconds(ws, 1)
            time.sleep(0.05)
            self.assertAlmostEqual(service.elapsed_seconds(ws, 1), t, places=6)

    def test_engine_digest_covers_catalog_and_go_mod(self):
        with tempfile.TemporaryDirectory() as td:
            eng = Path(td)
            (eng / "cmd" / "arena").mkdir(parents=True)
            (eng / "internal" / "data").mkdir(parents=True)
            (eng / "cmd" / "arena" / "main.go").write_text("package main\n", encoding="utf-8")
            (eng / "go.mod").write_text("module x\ngo 1.25\n", encoding="utf-8")
            (eng / "internal" / "data" / "catalog.json").write_text("{\"v\":1}", encoding="utf-8")
            d0 = plat_mod._engine_code_digest(eng)
            (eng / "internal" / "data" / "catalog.json").write_text("{\"v\":2}", encoding="utf-8")
            d1 = plat_mod._engine_code_digest(eng)
            self.assertNotEqual(d0, d1)
            (eng / "go.mod").write_text("module x\ngo 1.25.1\n", encoding="utf-8")
            self.assertNotEqual(d1, plat_mod._engine_code_digest(eng))

    def test_gate_rejects_unaccepted_freeze_and_side_mismatch(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            ws = root / "firefight@A"
            ws.mkdir()
            service.issue(ws, 1)
            write_candidate(ws, "v1")
            (ws / "deployment.json").write_text("{bad-json", encoding="utf-8")
            f = service.freeze(ws, 1)
            self.assertFalse(f["accepted"])
            called = []
            out = backend.contest_pipeline(
                [(ws, "firefight@A", "bot/main.go", "")], 1, scope="test",
                root=root, record_base=root / "rb",
                runner=lambda spec, ctx: called.append(1), go_exe="go",
            )
            self.assertIsNone(out)
            self.assertEqual(called, [])
            applies, entries = tstore.side_deployment_entries(
                {"version": 1, "side": "blue", "deployments": {"u": [1, 2]}}, "m1", "red")
            self.assertFalse(applies)
            self.assertEqual(entries, {})

    def test_judge_output_parser_rejects_mismatch_and_handles_void(self):
        import judge_runner
        with tempfile.TemporaryDirectory() as td:
            td = Path(td)
            spec = {"map_id": "m1", "seed": 3, "turns": 2, "blue": "A", "red": "B",
                    "result_json": str(td / "r.json"), "replay_json": str(td / "v.json")}
            rp, vp, jp = Path(spec["result_json"]), Path(spec["replay_json"]), Path(judge_runner.judge_report_path(spec))
            tstore.write_json_atomic(jp, {"final": {"winner": "void", "verdict": "J-VOID", "reason": "both"}, "engine": {}})
            out = judge_runner.parse_judge_outputs(spec, jp, 4, "", str(td / "l.log"))
            self.assertFalse(out["ok"])
            self.assertTrue(out["void"])

            tstore.write_json_atomic(rp, {"winner": "blue", "verdict": "score", "blue": "A", "red": "B",
                                          "map_id": "m1", "seed": 3})
            tstore.write_json_atomic(vp, {"outcome": {"winner": "blue"}})
            tstore.write_json_atomic(jp, {"final": {"winner": "red", "verdict": "score"},
                                          "engine": {"winner": "blue"}, "seed": 3})
            out2 = judge_runner.parse_judge_outputs(spec, jp, 0, "", str(td / "l.log"))
            self.assertFalse(out2["ok"])

    def test_posix_scripts_lf_mode_and_headless_help(self):
        with tempfile.TemporaryDirectory() as td:
            ws = Path(td) / "带空格 选手@A"
            ws.mkdir()
            service.issue(ws, 1)
            sh = ws / "workspace" / "本地对局.sh"
            self.assertTrue(sh.is_file())
            self.assertNotIn(b"\r", sh.read_bytes(), ".sh 不得含 CR")
            if os.name != "nt":
                self.assertTrue(os.access(sh, os.X_OK), ".sh 必须带可执行位")
            f = service.freeze(ws, 1)
            cfg = {"platform_script": str(APP_DIR / "arena_platform.py")}
            service.issue_half2_with_briefing(ws, cfg, "briefing", {})
            psh = ws / "workspace" / "对战平台.sh"
            self.assertTrue(psh.is_file() and b"\r" not in psh.read_bytes())
            if os.name != "nt":
                self.assertTrue(os.access(psh, os.X_OK))
            self.assertTrue((ws / "workspace" / "本地对局.cmd").is_file())

        import io
        from contextlib import redirect_stdout, redirect_stderr
        with mock.patch.object(sys, "argv", ["referee_desk.py", "--help"]), redirect_stdout(io.StringIO()):
            self.assertEqual(desk.main(), 0)
        with mock.patch.object(sys, "argv", ["referee_desk.py"]), mock.patch.object(desk, "TK_OK", False), redirect_stderr(io.StringIO()):
            self.assertEqual(desk.main(), 2)
        with mock.patch.object(sys, "argv", ["referee_desk.py"]), \
                mock.patch.object(desk, "TK_OK", True), mock.patch.object(sys, "platform", "linux"), \
                mock.patch.dict(os.environ, {"DISPLAY": ""}), redirect_stderr(io.StringIO()):
            self.assertEqual(desk.main(), 2)

    @unittest.skipIf(sys.platform.startswith("win"), "POSIX 进程组语义")
    def test_kill_process_tree_does_not_touch_caller_group(self):
        import subprocess
        from procutil import kill_process_tree, popen_group_kwargs
        own_pgid = os.getpgrp()
        code = ("import subprocess,time; c=subprocess.Popen(['sleep','30']); "
                "print(c.pid, flush=True); time.sleep(30)")
        p = subprocess.Popen([sys.executable, "-c", code], stdout=subprocess.PIPE, text=True, **popen_group_kwargs())
        child_pid = int(p.stdout.readline().strip())
        kill_process_tree(p)
        p.wait(timeout=5)
        self.assertIsNotNone(p.poll())
        self.assertEqual(os.getpgrp(), own_pgid)
        # 子进程已不处于运行状态（已退出或短暂僵尸待回收）
        st = subprocess.run(["ps", "-o", "stat=", "-p", str(child_pid)], capture_output=True, text=True).stdout.strip()
        self.assertTrue(not st or st.startswith("Z"), f"孙进程仍在运行：{st}")
        # Linux 下优先从 /proc 读取（不依赖 ps）也能识别当前进程的父子关系
        from procutil import _descendants
        me = os.getpid()
        p = subprocess.Popen(["sleep", "30"])
        try:
            self.assertIn(p.pid, _descendants(me))
        finally:
            p.kill()
            p.wait(timeout=5)


if __name__ == "__main__":
    unittest.main(verbosity=2)
