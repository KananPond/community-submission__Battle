#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""Firefight M7 · 三保险赛事存储与计分核心（纯标准库，零第三方依赖）。

三保险指：
  1. SQLite（结构化索引、账本、冻结记录、去重后的单局索引）；
  2. 原始 JSON 文件（批次 config / results.jsonl / 每局 result.json 与回放 replay.json / scores/*.json / manifest.json）；
  3. SHA-256 清单与哈希链（文件哈希写入 manifest，manifest 摘要再写回 SQLite；冻结 bot 目录与自测账本也有 SHA-256）。

设计不变量：
  · 正式比赛只使用「已冻结的 bot 快照目录」，绝不直接运行选手工作区里的活代码；
  · 某半场的赛程参数（图池、单局回合数、参赛名单、基础种子）在该半场第一局正式开跑时锁进 half_configs，
    保证「一次全员跑」与「分多次单模型切片跑」跑的是完全同一套赛程；
  · 单局唯一键 (half, map_id, seed, turns, blue, red, blue_sha, red_sha) 与换边方向绑定：
    跑 A 的切片时已跑过的 A vs B，在之后单独跑 B 的切片时直接校验哈希并复用，绝不重复打、绝不重复计；
  · 冻结的批次只追加不篡改；同一模型同一半场重跑会生成新批次并更新 active_freezes（仅在重新收卷时变化）。
"""

from __future__ import annotations

import hashlib
import json
import math
import os
import sqlite3
import time
import uuid
from contextlib import closing, contextmanager
from pathlib import Path
from typing import Any, Iterable

SCHEMA_VERSION = 1
DB_FILENAME = "tournament.sqlite3"


# ---------------------------------------------------------------- 哈希与 JSON 工具
def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: str | Path) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def canonical_json(obj: Any) -> bytes:
    return json.dumps(obj, ensure_ascii=False, sort_keys=True,
                      separators=(",", ":")).encode("utf-8")


def digest_obj(obj: Any) -> str:
    return sha256_bytes(canonical_json(obj))


def tree_digest(root: str | Path) -> str:
    """目录树摘要：对排序后的 (相对 POSIX 路径, 文件 sha256) 列表求 canonical sha256。

    忽略 __pycache__、.pyc、临时文件和 bot.exe 之类的编译产物（只哈希源码与配置）。
    """
    root = Path(root)
    entries = []
    if root.is_dir():
        for p in sorted(root.rglob("*")):
            if not p.is_file():
                continue
            rel = p.relative_to(root).as_posix()
            parts = rel.split("/")
            if any(part in ("__pycache__", ".git", "node_modules") for part in parts):
                continue
            if rel.endswith((".pyc", ".tmp")) or rel in ("manifest.json", "交卷记录.json"):
                continue
            entries.append([rel, sha256_file(p)])
    return digest_obj(entries)


def _atomic_write_bytes(path: Path, data: bytes) -> None:
    tmp = path.with_name(path.name + ".%s.tmp" % uuid.uuid4().hex)
    try:
        tmp.write_bytes(data)
        os.replace(tmp, path)
    finally:
        if tmp.exists():
            tmp.unlink()


def write_json_atomic(path: str | Path, obj: Any) -> str:
    """原子写 UTF-8 JSON（带换行，随机临时名避免并发互踩），返回文件字节 sha256。"""
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    data = (json.dumps(obj, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    _atomic_write_bytes(path, data)
    return sha256_bytes(data)


def write_jsonl_atomic(path: str | Path, rows: Iterable[Any]) -> str:
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    data = "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows).encode("utf-8")
    _atomic_write_bytes(path, data)
    return sha256_bytes(data)


def read_json(path: str | Path) -> Any:
    return json.loads(Path(path).read_text(encoding="utf-8"))


# ---------------------------------------------------------------- deployment.json 辅助（赛前自选部署）
def side_deployment_entries(raw: dict, map_id: str, side: str) -> tuple[bool, dict]:
    """从选手的 deployment.json 中提取指定地图、指定方的 {unit: [c,r]} 字典。

    返回 (是否适用于该地图, deployments 字典)。
    提取规则与 Go sim.ParseDeploymentJSON 对齐，但输出统一为干净 deployments（不带 side/map_id 元数据），
    供裁判台按本局蓝红方向生成临时单方部署文件传给 `arena judge --deployment-blue/red`。
    """
    if not isinstance(raw, dict):
        raise ValueError("deployment.json 顶层必须是对象")
    node = raw
    if isinstance(node.get("maps"), dict):
        maps = node["maps"]
        sub = maps.get(map_id) or maps.get("*")
        if sub is None:
            return False, {}
        node = sub
    mid = node.get("map_id")
    if isinstance(mid, str) and mid.strip() and mid != "*" and mid != map_id:
        return False, {}
    if isinstance(node.get("blue"), dict) or isinstance(node.get("red"), dict):
        block = node.get(side)
        deps = dict(block or {})
    else:
        declared_side = node.get("side")
        if isinstance(declared_side, str) and declared_side in ("blue", "red") and declared_side != side:
            return False, {}  # 单方绑定文件不套到另一方坐标（回退默认摆位）
        block = node.get("deployments")
        deps = dict(block) if isinstance(block, dict) else {
            k: v for k, v in node.items() if k not in ("version", "side", "map_id", "maps")
        }
    clean = {}
    for k, v in deps.items():
        if k in ("version", "side", "map_id"):
            continue
        clean[str(k)] = v
    return True, clean


def write_side_deployment_json(src_path: str | Path, map_id: str, side: str, out_path: str | Path) -> Path | None:
    """为某局某方写出规范化单方 deployment.json；若文件不适用该地图则返回 None（用想定区域默认摆位）。"""
    src_path = Path(src_path)
    if not src_path or not src_path.is_file():
        return None
    raw = read_json(src_path)
    applies, entries = side_deployment_entries(raw, map_id, side)
    if not applies or not entries:
        return None
    write_json_atomic(out_path, {
        "version": 1, "map_id": map_id, "side": side, "deployments": entries,
    })
    return Path(out_path)


# ---------------------------------------------------------------- 赛程与计分数学
def derive_seed(base_seed: int, half: int, map_id: str, a: str, b: str) -> int:
    """无序对阵 {A,B} 在同一张图上的固定种子：换边两局共用同一种子，与切片执行顺序无关。"""
    lo, hi = sorted((str(a), str(b)))
    raw = "ff-m7|%d|%s|%s|%s|%d" % (int(half), map_id, lo, hi, int(base_seed))
    return int.from_bytes(hashlib.sha256(raw.encode("utf-8")).digest()[:4], "big")


def expected_schedule(half_cfg: dict) -> list[dict]:
    """展开一场半场的完整标准赛程：每对选手 × 每张图 × 换边两局（同种子）。"""
    maps = list(half_cfg["maps"])
    turns = int(half_cfg["turns"])
    base_seed = int(half_cfg.get("base_seed", 20261223))
    parts = sorted(half_cfg["participants"])
    legs = []
    for map_id in maps:
        for i, a in enumerate(parts):
            for b in parts[i + 1:]:
                seed = derive_seed(base_seed, int(half_cfg["half"]), map_id, a, b)
                legs.append({"map_id": map_id, "seed": seed, "turns": turns,
                             "blue": a, "red": b, "leg": 1})
                legs.append({"map_id": map_id, "seed": seed, "turns": turns,
                             "blue": b, "red": a, "leg": 2})
    return legs


def leg_unique_key(half: int, leg: dict, blue_sha: str, red_sha: str) -> str:
    return "%d|%s|%d|%d|%s|%s|%s|%s" % (
        int(half), leg["map_id"], int(leg["seed"]), int(leg["turns"]),
        leg["blue"], leg["red"], blue_sha, red_sha)


def build_series(records: list[dict]) -> list[dict]:
    """与 Go internal/rating.BuildSeries 完全同构的小系列汇总（R-1.5）。

    入参 records 每项需含 blue/red/map_id/seed/winner/remaining{blue,red}/verdict。
    返回按 (map_id, A, B) 排序的系列列表；A 为字典序较小的参赛 ID。
    """
    groups: dict[tuple[str, str, str], list[dict]] = {}
    for r in records:
        blue, red = r["blue"], r["red"]
        a, b = (blue, red) if blue <= red else (red, blue)
        groups.setdefault((r["map_id"], a, b), []).append(r)
    out = []
    for (map_id, a, b) in sorted(groups):
        legs = sorted(groups[(map_id, a, b)], key=lambda r: (
            r["blue"], r["red"], int(r.get("seed", 0)), r.get("winner", ""),
            r.get("verdict", ""), float(r["remaining"]["blue"]),
            float(r["remaining"]["red"]), int(r.get("turns", 0)), r.get("id", "")))
        s = {"map_id": map_id, "a": a, "b": b, "legs": len(legs),
             "complete": len(legs) == 2, "points_a": 0.0, "points_b": 0.0,
             "remaining_a": 0.0, "remaining_b": 0.0, "winner": "draw",
             "score_a": 0.5, "method": "draw", "details": []}
        for rec in legs:
            a_blue = rec["blue"] == a
            w = rec["winner"]
            s_a = 1.0 if w == "blue" and a_blue else (1.0 if w == "red" and not a_blue else 0.0)
            if w == "draw":
                s_a = 0.5
            rem = rec["remaining"]
            ra, rb = (float(rem["blue"]), float(rem["red"])) if a_blue else (
                float(rem["red"]), float(rem["blue"]))
            s["points_a"] += s_a
            s["points_b"] += 1.0 - s_a
            s["remaining_a"] += ra
            s["remaining_b"] += rb
            s["details"].append({"blue": rec["blue"], "red": rec["red"], "winner": w,
                                 "seed": int(rec.get("seed", 0)), "verdict": rec.get("verdict", ""),
                                 "remaining_a": round(ra, 6), "remaining_b": round(rb, 6)})
        if s["points_a"] > s["points_b"] + 1e-12:
            s.update(winner=a, score_a=1.0, method="points")
        elif s["points_b"] > s["points_a"] + 1e-12:
            s.update(winner=b, score_a=0.0, method="points")
        elif s["remaining_a"] > s["remaining_b"] + 1e-9:
            s.update(winner=a, score_a=1.0, method="remaining")
        elif s["remaining_b"] > s["remaining_a"] + 1e-9:
            s.update(winner=b, score_a=0.0, method="remaining")
        else:
            s.update(winner="draw", score_a=0.5, method="draw")
        for k in ("points_a", "points_b", "remaining_a", "remaining_b"):
            s[k] = round(s[k], 6)
        out.append(s)
    return out


def half_scores_from_records(records: list[dict], participants: Iterable[str]) -> dict[str, dict]:
    """计算每个选手的小系列场均分 S：系列胜得 1、平得 0.5、负得 0，再对小系列取平均。

    同时给出胜负平系列计数、场均累计小系列分和场均剩余战力差（用于同 S 破平与展示）。
    """
    parts = sorted(participants)
    series = build_series(records)
    stats = {p: {"contestant": p, "s": None, "series_count": 0, "wins": 0, "draws": 0,
                 "losses": 0, "legs_used": 0, "points_sum": 0.0, "rem_diff_sum": 0.0,
                 "series_details": []} for p in parts}
    for ser in series:
        a, b = ser["a"], ser["b"]
        for who, score, pts, ra, rb, won_flag in (
            (a, ser["score_a"], ser["points_a"], ser["remaining_a"], ser["remaining_b"],
             ser["winner"] == a),
            (b, 1.0 - ser["score_a"], ser["points_b"], ser["remaining_b"], ser["remaining_a"],
             ser["winner"] == b),
        ):
            if who not in stats:
                stats[who] = {"contestant": who, "s": None, "series_count": 0, "wins": 0,
                              "draws": 0, "losses": 0, "legs_used": 0, "points_sum": 0.0,
                              "rem_diff_sum": 0.0, "series_details": []}
            st = stats[who]
            st["series_count"] += 1
            st["legs_used"] += ser["legs"]
            st["points_sum"] += pts
            st["rem_diff_sum"] += ra - rb
            if won_flag:
                st["wins"] += 1
            elif ser["winner"] == "draw":
                st["draws"] += 1
            else:
                st["losses"] += 1
            st["series_details"].append({"map_id": ser["map_id"], "opponent": b if who == a else a,
                                         "score": score, "winner": ser["winner"],
                                         "method": ser["method"]})
    for st in stats.values():
        n = st["series_count"]
        if n > 0:
            st["s"] = round(sum(d["score"] for d in st["series_details"]) / n, 6)
        st["points_sum"] = round(st["points_sum"], 6)
        st["rem_diff_sum"] = round(st["rem_diff_sum"], 6)
    return stats


def rank_half_scores(scores: dict[str, dict]) -> list[dict]:
    """上半场/下半场半场得分排名：S 降序 → 累计系列分降序 → 场均剩余战力差降序 → ID 升序。"""
    rows = [dict(v) for v in scores.values()]
    rows.sort(key=lambda r: (
        -(r["s"] if r["s"] is not None else -1.0),
        -r["points_sum"],
        -(r["rem_diff_sum"] / r["legs_used"] if r["legs_used"] else 0.0),
        r["contestant"]))
    prev_key, rank = None, 0
    for i, r in enumerate(rows, 1):
        avg_rem = r["rem_diff_sum"] / r["legs_used"] if r["legs_used"] else 0.0
        key = (round(r["s"], 6) if r["s"] is not None else None,
               round(r["points_sum"], 6), round(avg_rem, 6))
        if key != prev_key:
            rank = i
            prev_key = key
        r["rank"] = rank
    return rows


def compute_total_score(s_up: float, s_down: float, w1: float = 0.8, w2: float = 0.2) -> dict:
    """总分 = w1·S下 + w2·(S下 − S上)。进步指数 D = S下 − S上（有正有负）。"""
    delta = s_down - s_up
    return {"s_up": round(s_up, 6), "s_down": round(s_down, 6), "delta": round(delta, 6),
            "w1": float(w1), "w2": float(w2), "total": round(w1 * s_down + w2 * delta, 6)}


def allocate_selftest_points(ranking: list[dict], max_points: int = 2400, min_points: int = 1200) -> dict[str, dict]:
    """按上半场排名线性分配自测积分：第 1 名拿 max_points，末名拿 min_points（N=1 拿 max_points）。"""
    n = len(ranking)
    out = {}
    for item in ranking:
        r = int(item["rank"])
        # 用 item 在榜上的位置对应名次区间（处理并列时按名次比例插值）
        if n <= 1:
            pts = int(max_points)
        else:
            frac = max(0.0, min(1.0, (r - 1) / (n - 1)))
            pts = int(round(max_points - (max_points - min_points) * frac))
        out[item["contestant"]] = {"contestant": item["contestant"], "half1_rank": r,
                                   "half1_s": item["s"], "allocated": pts}
    return out


def allocate_all_from_half1(store: "Store", max_points: int = 2400, min_points: int = 1200) -> dict[str, dict]:
    """读取已冻结的上半场榜，给所有上榜模型幂等分配自测积分；上半场榜未冻结则抛错。"""
    meta = store.standings_meta(1)
    if not meta or not meta.get("frozen"):
        raise ValueError("上半场正式排名尚未冻结发布，无法分配自测积分。")
    ranking = store.standings(1)
    alloc = allocate_selftest_points(ranking, max_points, min_points)
    for item in ranking:
        a = alloc[item["contestant"]]
        store.ensure_selftest_budget(item["contestant"], a["allocated"], a["half1_rank"])
    store.write_ledger_mirror()
    return alloc


# ---------------------------------------------------------------- SQLite 存储
class Store:
    """一个赛事作用域（正式 match-records 或测试 tests/test-results）的存储句柄。"""

    def __init__(self, record_base: str | Path):
        self.record_base = Path(record_base).resolve()
        self.record_base.mkdir(parents=True, exist_ok=True)
        self.db_path = self.record_base / DB_FILENAME
        self._init_db()

    def connect(self) -> sqlite3.Connection:
        conn = sqlite3.connect(str(self.db_path), timeout=30.0)
        conn.row_factory = sqlite3.Row
        conn.execute("PRAGMA foreign_keys = ON")
        return conn

    @contextmanager
    def tx(self, immediate: bool = False):
        conn = self.connect()
        try:
            conn.execute("BEGIN IMMEDIATE" if immediate else "BEGIN")
            yield conn
            conn.commit()
        except Exception:
            conn.rollback()
            raise
        finally:
            conn.close()

    def _init_db(self) -> None:
        with self.tx(immediate=True) as c:
            c.executescript("""
            PRAGMA journal_mode=WAL;
            CREATE TABLE IF NOT EXISTS meta (k TEXT PRIMARY KEY, v TEXT NOT NULL);
            CREATE TABLE IF NOT EXISTS contestants (
                id TEXT PRIMARY KEY, ws_path TEXT NOT NULL, label TEXT NOT NULL, created_at REAL NOT NULL
            );
            CREATE TABLE IF NOT EXISTS freezes (
                contestant TEXT NOT NULL, half INTEGER NOT NULL, tree_sha256 TEXT NOT NULL,
                orbat_sha256 TEXT, country TEXT, snapshot_dir TEXT NOT NULL,
                manifest_sha256 TEXT NOT NULL, used_minutes REAL, frozen_at REAL NOT NULL,
                PRIMARY KEY (contestant, half, tree_sha256)
            );
            CREATE TABLE IF NOT EXISTS active_freezes (
                contestant TEXT NOT NULL, half INTEGER NOT NULL, tree_sha256 TEXT NOT NULL,
                updated_at REAL NOT NULL, PRIMARY KEY (contestant, half)
            );
            CREATE TABLE IF NOT EXISTS half_configs (
                half INTEGER PRIMARY KEY, config_json TEXT NOT NULL, config_sha256 TEXT NOT NULL,
                locked_at REAL NOT NULL
            );
            CREATE TABLE IF NOT EXISTS batches (
                batch_id TEXT PRIMARY KEY, half INTEGER NOT NULL, scope TEXT NOT NULL,
                target_json TEXT NOT NULL, status TEXT NOT NULL, dir_path TEXT NOT NULL,
                manifest_sha256 TEXT NOT NULL, bot_set_sha256 TEXT NOT NULL,
                summary_json TEXT NOT NULL, created_at REAL NOT NULL
            );
            CREATE TABLE IF NOT EXISTS matches (
                match_key TEXT PRIMARY KEY, half INTEGER NOT NULL, map_id TEXT NOT NULL,
                seed INTEGER NOT NULL, turns INTEGER NOT NULL, blue TEXT NOT NULL, red TEXT NOT NULL,
                blue_sha TEXT NOT NULL, red_sha TEXT NOT NULL, winner TEXT NOT NULL,
                verdict TEXT, grade_code TEXT, remaining_blue REAL NOT NULL, remaining_red REAL NOT NULL,
                total_blue REAL NOT NULL, total_red REAL NOT NULL, turns_played INTEGER NOT NULL,
                finished INTEGER NOT NULL, result_path TEXT NOT NULL, result_sha256 TEXT NOT NULL,
                replay_path TEXT NOT NULL, replay_sha256 TEXT NOT NULL,
                batch_id TEXT NOT NULL, created_at REAL NOT NULL,
                UNIQUE(half, map_id, seed, turns, blue, red, blue_sha, red_sha)
            );
            CREATE INDEX IF NOT EXISTS idx_matches_half ON matches(half, blue, red);
            CREATE TABLE IF NOT EXISTS score_records (
                record_id TEXT PRIMARY KEY, batch_id TEXT NOT NULL, contestant TEXT NOT NULL,
                half INTEGER NOT NULL, s REAL, series_count INTEGER NOT NULL, complete INTEGER NOT NULL,
                record_json_path TEXT NOT NULL, record_sha256 TEXT NOT NULL, created_at REAL NOT NULL
            );
            CREATE TABLE IF NOT EXISTS half_standings (
                half INTEGER NOT NULL, contestant TEXT NOT NULL, rank INTEGER NOT NULL,
                s REAL, payload_json TEXT NOT NULL, payload_sha256 TEXT NOT NULL,
                source TEXT NOT NULL, updated_at REAL NOT NULL, PRIMARY KEY (half, contestant)
            );
            CREATE TABLE IF NOT EXISTS half_standings_meta (
                half INTEGER PRIMARY KEY, frozen INTEGER NOT NULL, standings_sha256 TEXT NOT NULL,
                payload_json TEXT NOT NULL, updated_at REAL NOT NULL
            );
            CREATE TABLE IF NOT EXISTS selftest_budgets (
                contestant TEXT PRIMARY KEY, half INTEGER NOT NULL, allocated INTEGER NOT NULL,
                half1_rank INTEGER NOT NULL, created_at REAL NOT NULL
            );
            CREATE TABLE IF NOT EXISTS selftest_ledger (
                seq INTEGER PRIMARY KEY AUTOINCREMENT, entry_id TEXT UNIQUE NOT NULL,
                contestant TEXT NOT NULL, delta INTEGER NOT NULL, balance_after INTEGER NOT NULL,
                kind TEXT NOT NULL, detail_json TEXT NOT NULL, prev_hash TEXT NOT NULL,
                entry_hash TEXT NOT NULL, created_at REAL NOT NULL
            );
            """)

    # ---------------- 选手注册与半场配置锁
    def register_contestants(self, entries: Iterable[tuple[str, str, str]]) -> None:
        now = time.time()
        with self.tx(immediate=True) as c:
            for cid, ws_path, label in entries:
                c.execute("INSERT INTO contestants(id, ws_path, label, created_at) VALUES(?,?,?,?) "
                          "ON CONFLICT(id) DO UPDATE SET ws_path=excluded.ws_path, label=excluded.label",
                          (cid, str(ws_path), label, now))

    def contestants(self) -> list[dict]:
        with closing(self.connect()) as c:
            rows = c.execute("SELECT * FROM contestants ORDER BY id").fetchall()
        return [dict(r) for r in rows]

    def get_half_config(self, half: int) -> dict | None:
        with closing(self.connect()) as c:
            r = c.execute("SELECT config_json FROM half_configs WHERE half=?", (int(half),)).fetchone()
        return json.loads(r["config_json"]) if r else None

    def lock_half_config(self, half: int, cfg: dict) -> dict:
        """首次正式开跑锁定该半场参数；已锁定时若参数不一致则报错（防止切片口径混用）。"""
        payload = dict(cfg, half=int(half))
        with self.tx(immediate=True) as c:
            row = c.execute("SELECT config_json FROM half_configs WHERE half=?", (int(half),)).fetchone()
            if row:
                cur = json.loads(row["config_json"])
                if cur != payload:
                    raise ValueError("第 %d 半场正式赛程已锁定（maps/turns/participants 不可中途更改）：\n"
                                     "已锁定：%s\n本次请求：%s" % (
                                         half, json.dumps(cur, ensure_ascii=False),
                                         json.dumps(payload, ensure_ascii=False)))
                return cur
            c.execute("INSERT INTO half_configs(half, config_json, config_sha256, locked_at) VALUES(?,?,?,?)",
                      (int(half), json.dumps(payload, ensure_ascii=False, sort_keys=True), digest_obj(payload), time.time()))
        return payload

    # ---------------- 冻结 bot 快照
    def record_freeze(self, contestant: str, half: int, tree_sha: str, orbat_sha: str | None,
                      country: str, snapshot_dir: Path, manifest_sha: str,
                      used_minutes: float, set_active: bool = True) -> None:
        now = time.time()
        with self.tx(immediate=True) as c:
            c.execute("INSERT OR IGNORE INTO freezes(contestant, half, tree_sha256, orbat_sha256, country, "
                      "snapshot_dir, manifest_sha256, used_minutes, frozen_at) VALUES(?,?,?,?,?,?,?,?,?)",
                      (contestant, int(half), tree_sha, orbat_sha, country, str(snapshot_dir),
                       manifest_sha, used_minutes, now))
            if set_active:
                c.execute("INSERT INTO active_freezes(contestant, half, tree_sha256, updated_at) VALUES(?,?,?,?) "
                          "ON CONFLICT(contestant, half) DO UPDATE SET tree_sha256=excluded.tree_sha256, "
                          "updated_at=excluded.updated_at", (contestant, int(half), tree_sha, now))

    def active_freeze_rows(self, half: int) -> dict[str, dict]:
        with closing(self.connect()) as c:
            rows = c.execute(
                "SELECT f.* FROM active_freezes a JOIN freezes f "
                "ON f.contestant=a.contestant AND f.half=a.half AND f.tree_sha256=a.tree_sha256 "
                "WHERE a.half=?", (int(half),)).fetchall()
        return {r["contestant"]: dict(r) for r in rows}

    def freeze_row(self, contestant: str, half: int, tree_sha: str | None = None) -> dict | None:
        with closing(self.connect()) as c:
            if tree_sha is None:
                r = c.execute(
                    "SELECT f.* FROM active_freezes a JOIN freezes f ON f.contestant=a.contestant "
                    "AND f.half=a.half AND f.tree_sha256=a.tree_sha256 WHERE a.contestant=? AND a.half=?",
                    (contestant, int(half))).fetchone()
            else:
                r = c.execute("SELECT * FROM freezes WHERE contestant=? AND half=? AND tree_sha256=?",
                              (contestant, int(half), tree_sha)).fetchone()
        return dict(r) if r else None

    # ---------------- 单局入库、查询与去重
    def insert_match(self, m: dict) -> bool:
        """插入一局；返回 True 表示新增，False 表示已存在（不覆盖）。若已存在且内容不同则抛错。"""
        with self.tx(immediate=True) as c:
            r = c.execute("SELECT * FROM matches WHERE match_key=?", (m["match_key"],)).fetchone()
            if r:
                for k in ("winner", "result_sha256", "replay_sha256"):
                    if r[k] != m[k]:
                        raise RuntimeError("对局唯一键冲突且内容不一致（三保险拒绝覆盖）：%s 字段 %s" % (m["match_key"], k))
                return False
            cols = ["match_key", "half", "map_id", "seed", "turns", "blue", "red", "blue_sha", "red_sha",
                    "winner", "verdict", "grade_code", "remaining_blue", "remaining_red", "total_blue",
                    "total_red", "turns_played", "finished", "result_path", "result_sha256", "replay_path",
                    "replay_sha256", "batch_id", "created_at"]
            c.execute("INSERT INTO matches(%s) VALUES(%s)" % (",".join(cols), ",".join("?" for _ in cols)),
                      tuple(m[k] for k in cols))
            return True

    def active_matches(self, half: int, map_ids: list[str] | None = None, turns: int | None = None) -> list[dict]:
        """只取「双方当前 active 冻结 bot 版本」对应的对局，保证重收卷后旧 bot 的成绩不混入。"""
        sql = ("SELECT m.* FROM matches m WHERE m.half=? "
               "AND (EXISTS(SELECT 1 FROM active_freezes ab WHERE ab.contestant=m.blue "
               "     AND ab.half=m.half AND ab.tree_sha256=m.blue_sha) OR m.blue_sha LIKE 'baseline:%') "
               "AND (EXISTS(SELECT 1 FROM active_freezes ar WHERE ar.contestant=m.red "
               "     AND ar.half=m.half AND ar.tree_sha256=m.red_sha) OR m.red_sha LIKE 'baseline:%')")
        params: list[Any] = [int(half)]
        if map_ids is not None:
            sql += " AND m.map_id IN (%s)" % ",".join("?" for _ in map_ids)
            params.extend(map_ids)
        if turns is not None:
            sql += " AND m.turns=?"
            params.append(int(turns))
        sql += " ORDER BY m.map_id, m.seed, m.blue, m.red"
        with closing(self.connect()) as c:
            rows = c.execute(sql, params).fetchall()
        return [dict(r) for r in rows]

    def match_rows_for_keys(self, keys: Iterable[str]) -> list[dict]:
        keys = list(keys)
        out = []
        with closing(self.connect()) as c:
            for i in range(0, len(keys), 400):
                chunk = keys[i:i + 400]
                rows = c.execute("SELECT * FROM matches WHERE match_key IN (%s)" %
                                 ",".join("?" for _ in chunk), chunk).fetchall()
                out.extend(dict(r) for r in rows)
        by_key = {r["match_key"]: r for r in out}
        return [by_key[k] for k in keys if k in by_key]

    @staticmethod
    def match_row_to_record(m: dict) -> dict:
        """转成 M6 `MatchRecord` 结构（供 series/arena rate 与 S 计算共用）。"""
        return {
            "version": 1, "id": m["match_key"], "map_id": m["map_id"],
            "seed": int(m["seed"]), "blue": m["blue"], "red": m["red"], "winner": m["winner"],
            "verdict": m.get("verdict") or "", "grade_code": m.get("grade_code") or "",
            "remaining": {"blue": float(m["remaining_blue"]), "red": float(m["remaining_red"])},
            "totals": {"blue": float(m["total_blue"]), "red": float(m["total_red"])},
            "turns": int(m.get("turns_played", 0)), "finished": bool(m.get("finished", 0)),
            "replay": m["replay_path"], "result_json": m["result_path"],
        }

    # ---------------- 批次、个人冻结分数与榜
    def record_batch(self, batch_id: str, half: int, scope: str, targets: list[str], status: str,
                     dir_path: Path, manifest_sha: str, summary: dict) -> None:
        bot_set = digest_obj({c: s for c, s in sorted(self.active_bot_map(half).items())})
        with self.tx(immediate=True) as c:
            c.execute("INSERT INTO batches(batch_id, half, scope, target_json, status, dir_path, "
                      "manifest_sha256, bot_set_sha256, summary_json, created_at) VALUES(?,?,?,?,?,?,?,?,?,?)",
                      (batch_id, int(half), scope, json.dumps(targets, ensure_ascii=False), status,
                       str(dir_path), manifest_sha, bot_set,
                       json.dumps(summary, ensure_ascii=False, sort_keys=True), time.time()))

    def active_bot_map(self, half: int) -> dict[str, str]:
        with closing(self.connect()) as c:
            rows = c.execute("SELECT contestant, tree_sha256 FROM active_freezes WHERE half=?", (int(half),)).fetchall()
        return {r["contestant"]: r["tree_sha256"] for r in rows}

    def save_score_record(self, batch_id: str, contestant: str, half: int, stats: dict,
                          complete: bool, path: Path, file_sha: str) -> str:
        payload = {"contestant": contestant, "half": int(half), "s": stats.get("s"),
                   "series_count": stats.get("series_count", 0), "record_sha256": file_sha}
        rid = digest_obj(payload)
        with self.tx(immediate=True) as c:
            c.execute("INSERT OR IGNORE INTO score_records(record_id, batch_id, contestant, half, s, "
                      "series_count, complete, record_json_path, record_sha256, created_at) "
                      "VALUES(?,?,?,?,?,?,?,?,?,?)",
                      (rid, batch_id, contestant, int(half), stats.get("s"), stats.get("series_count", 0),
                       1 if complete else 0, str(path), file_sha, time.time()))
        return rid

    def latest_score_records(self, half: int) -> dict[str, dict]:
        with closing(self.connect()) as c:
            rows = c.execute(
                "SELECT s.* FROM score_records s JOIN (SELECT contestant, MAX(created_at) mx FROM score_records "
                "WHERE half=? GROUP BY contestant) t ON t.contestant=s.contestant AND t.mx=s.created_at "
                "WHERE s.half=? ORDER BY s.contestant", (int(half), int(half))).fetchall()
        return {r["contestant"]: dict(r) for r in rows}

    def publish_standings(self, half: int, rows: list[dict], frozen: bool, source: str) -> str:
        meta = {"half": int(half), "frozen": bool(frozen), "source": source, "rows": rows}
        meta_sha = digest_obj(meta)
        now = time.time()
        with self.tx(immediate=True) as c:
            c.execute("DELETE FROM half_standings WHERE half=?", (int(half),))
            for r in rows:
                pjson = json.dumps(r, ensure_ascii=False, sort_keys=True)
                c.execute("INSERT INTO half_standings(half, contestant, rank, s, payload_json, "
                          "payload_sha256, source, updated_at) VALUES(?,?,?,?,?,?,?,?)",
                          (int(half), r["contestant"], int(r["rank"]), r.get("s"), pjson,
                           sha256_bytes(pjson.encode("utf-8")), source, now))
            c.execute("INSERT INTO half_standings_meta(half, frozen, standings_sha256, payload_json, updated_at) "
                      "VALUES(?,?,?,?,?) ON CONFLICT(half) DO UPDATE SET frozen=excluded.frozen, "
                      "standings_sha256=excluded.standings_sha256, payload_json=excluded.payload_json, "
                      "updated_at=excluded.updated_at",
                      (int(half), 1 if frozen else 0, meta_sha,
                       json.dumps(meta, ensure_ascii=False, sort_keys=True), now))
        return meta_sha

    def standings(self, half: int) -> list[dict]:
        with closing(self.connect()) as c:
            rows = c.execute("SELECT payload_json FROM half_standings WHERE half=? ORDER BY rank, contestant",
                             (int(half),)).fetchall()
        return [json.loads(r["payload_json"]) for r in rows]

    def standings_meta(self, half: int) -> dict | None:
        with closing(self.connect()) as c:
            r = c.execute("SELECT * FROM half_standings_meta WHERE half=?", (int(half),)).fetchone()
        return dict(r) if r else None

    # ---------------- 自测积分账本（只追加，哈希链）
    def ensure_selftest_budget(self, contestant: str, allocated: int, half1_rank: int) -> None:
        with self.tx(immediate=True) as c:
            row = c.execute("SELECT allocated FROM selftest_budgets WHERE contestant=?", (contestant,)).fetchone()
            if row:
                return
            now = time.time()
            c.execute("INSERT INTO selftest_budgets(contestant, half, allocated, half1_rank, created_at) "
                      "VALUES(?,?,?,?,?)", (contestant, 2, int(allocated), int(half1_rank), now))
            self._append_ledger_tx(c, contestant, int(allocated), "allocate",
                                   {"half1_rank": int(half1_rank), "allocated": int(allocated)}, now)

    def _append_ledger_tx(self, c: sqlite3.Connection, contestant: str, delta: int,
                          kind: str, detail: dict, now: float) -> dict:
        last = c.execute("SELECT entry_hash FROM selftest_ledger ORDER BY seq DESC LIMIT 1").fetchone()
        prev_hash = last["entry_hash"] if last else "0" * 64
        bal_row = c.execute("SELECT COALESCE(SUM(delta),0) bal FROM selftest_ledger WHERE contestant=?",
                            (contestant,)).fetchone()
        balance = int(bal_row["bal"]) + int(delta)
        body = {"contestant": contestant, "delta": int(delta), "balance_after": balance, "kind": kind,
                "detail": detail, "prev_hash": prev_hash, "created_at": now}
        entry_hash = digest_obj(body)
        eid = entry_hash[:32]
        c.execute("INSERT INTO selftest_ledger(entry_id, contestant, delta, balance_after, kind, detail_json, "
                  "prev_hash, entry_hash, created_at) VALUES(?,?,?,?,?,?,?,?,?)",
                  (eid, contestant, int(delta), balance, kind, json.dumps(detail, ensure_ascii=False, sort_keys=True),
                   prev_hash, entry_hash, now))
        return dict(body, entry_id=eid, entry_hash=entry_hash)

    def debit_selftest(self, contestant: str, cost: int, detail: dict) -> tuple[bool, int, dict | None]:
        """单局原子扣费：余额不足则一分钱不扣、返回 (False, balance, None)。"""
        with self.tx(immediate=True) as c:
            row = c.execute("SELECT COALESCE(SUM(delta),0) bal FROM selftest_ledger WHERE contestant=?",
                            (contestant,)).fetchone()
            bal = int(row["bal"])
            if bal < int(cost):
                return False, bal, None
            entry = self._append_ledger_tx(c, contestant, -int(cost), "selftest_debit", detail, time.time())
            return True, bal - int(cost), entry

    def refund_selftest(self, contestant: str, amount: int, detail: dict) -> dict:
        """平台/引擎侧异常导致对局未产出时全额退回该次扣费（只追加正向补偿记录，不改历史）。"""
        with self.tx(immediate=True) as c:
            return self._append_ledger_tx(c, contestant, int(amount), "refund", detail, time.time())

    def write_ledger_mirror(self) -> Path:
        """把全量积分账本导出成 JSON 并附总 SHA-256，实现 SQLite + JSON + SHA-256 三保险。"""
        with closing(self.connect()) as c:
            rows = [dict(r) for r in c.execute(
                "SELECT entry_id, contestant, delta, balance_after, kind, detail_json, prev_hash, "
                "entry_hash, created_at FROM selftest_ledger ORDER BY seq").fetchall()]
        for r in rows:
            r["detail"] = json.loads(r.pop("detail_json"))
        payload = {"entries": rows}
        payload["ledger_sha256"] = digest_obj(rows)
        path = self.record_base / "selftest-ledger.json"
        write_json_atomic(path, payload)
        return path

    def budget_status(self, contestant: str) -> dict:
        with closing(self.connect()) as c:
            b = c.execute("SELECT * FROM selftest_budgets WHERE contestant=?", (contestant,)).fetchone()
            rows = c.execute("SELECT delta, kind FROM selftest_ledger WHERE contestant=?", (contestant,)).fetchall()
        alloc = int(b["allocated"]) if b else 0
        # 与账本 balance_after / debit_selftest 一致：余额是全部 delta 之和（退款是正 delta）。
        balance = sum(int(r["delta"]) for r in rows) if rows else alloc
        refunded = sum(int(r["delta"]) for r in rows if r["kind"] == "refund" and int(r["delta"]) > 0)
        used = max(0, alloc - balance)
        return {"contestant": contestant, "allocated": alloc, "used": used, "balance": balance,
                "refunded": refunded, "half1_rank": int(b["half1_rank"]) if b else None,
                "selftest_games_started": sum(1 for r in rows if r["kind"] == "selftest_debit")}


# ---------------------------------------------------------------- 三保险完整性校验
def finalize_batch_files(batch_dir: Path) -> tuple[str, dict]:
    """写出批次 manifest.json（列出除自身外全部文件的 sha256），返回 (manifest摘要, manifest对象)。"""
    batch_dir = Path(batch_dir)
    files = {}
    for p in sorted(batch_dir.rglob("*")):
        if not p.is_file() or p.name == "manifest.json":
            continue
        rel = p.relative_to(batch_dir).as_posix()
        files[rel] = {"sha256": sha256_file(p), "bytes": p.stat().st_size}
    m = {"version": 1, "files": files, "manifest_sha256": digest_obj(files)}
    write_json_atomic(batch_dir / "manifest.json", m)
    return m["manifest_sha256"], m


def verify_integrity(record_base: str | Path, half: int | None = None) -> dict:
    """校验 SQLite ↔ 原始 JSON ↔ SHA-256 三方一致性，以及 bot 冻结快照树哈希。返回报告 dict。"""
    store = Store(record_base)
    errors: list[str] = []
    checked_files = 0
    checked_batches = 0
    checked_matches = 0
    checked_freezes = 0
    checked_scores = 0

    # 1. 冻结 bot 快照目录树哈希
    with closing(store.connect()) as c:
        freezes = [dict(r) for r in c.execute("SELECT * FROM freezes").fetchall()]
        batches = [dict(r) for r in c.execute(
            "SELECT * FROM batches WHERE (?1 IS NULL OR half=?1) ORDER BY created_at", (half,)).fetchall()]
        matches = [dict(r) for r in c.execute(
            "SELECT * FROM matches WHERE (?1 IS NULL OR half=?1)", (half,)).fetchall()]
        scores = [dict(r) for r in c.execute("SELECT * FROM score_records").fetchall()]
        ledger = [dict(r) for r in c.execute("SELECT * FROM selftest_ledger ORDER BY seq").fetchall()]

    for f in freezes:
        snap = Path(f["snapshot_dir"])
        if not snap.is_dir():
            errors.append("冻结 bot 快照目录不存在：%s" % snap)
            continue
        checked_freezes += 1
        if tree_digest(snap) != f["tree_sha256"]:
            errors.append("冻结 bot 快照树哈希不符：%s (%s)" % (f["contestant"], f["tree_sha256"][:16]))

    # 2. 批次 manifest 与磁盘文件
    for b in batches:
        bdir = Path(b["dir_path"])
        mp = bdir / "manifest.json"
        if not mp.is_file():
            errors.append("批次缺少 manifest.json：%s" % bdir)
            continue
        try:
            m = read_json(mp)
        except Exception as e:  # noqa: BLE001
            errors.append("manifest.json 无法解析：%s (%s)" % (bdir, e))
            continue
        if digest_obj(m.get("files", {})) != m.get("manifest_sha256") or m.get("manifest_sha256") != b["manifest_sha256"]:
            errors.append("批次 manifest 摘要与 DB/内容不一致：%s" % bdir.name)
            continue
        for rel, meta in m["files"].items():
            fp = bdir / rel
            if not fp.is_file():
                errors.append("批次文件缺失：%s/%s" % (bdir.name, rel))
            else:
                checked_files += 1
                if sha256_file(fp) != meta["sha256"]:
                    errors.append("批次文件 SHA-256 不符（被篡改？）：%s/%s" % (bdir.name, rel))
        checked_batches += 1

    # 3. 单局 DB 字段 ↔ 原始 result.json ↔ 文件 sha256
    for m in matches:
        rp, vp = Path(m["result_path"]), Path(m["replay_path"])
        if not rp.is_file() or not vp.is_file():
            errors.append("单局 result/replay 文件缺失：%s" % m["match_key"])
            continue
        if sha256_file(rp) != m["result_sha256"] or sha256_file(vp) != m["replay_sha256"]:
            errors.append("单局 result/replay 文件 SHA-256 与 DB 不符：%s" % m["match_key"])
            continue
        try:
            rj = read_json(rp)
            if (rj.get("blue") != m["blue"] or rj.get("red") != m["red"]
                    or rj.get("winner") != m["winner"]):
                errors.append("result.json 内容与 DB 行不一致：%s" % m["match_key"])
        except Exception as e:  # noqa: BLE001
            errors.append("result.json 解析失败：%s (%s)" % (rp, e))
        checked_matches += 1

    # 4. 个人冻结分数文件
    for s in scores:
        p = Path(s["record_json_path"])
        if not p.is_file() or sha256_file(p) != s["record_sha256"]:
            errors.append("个人得分冻结 JSON 缺失或哈希不符：%s" % p)

    # 5. 自测积分账本哈希链与余额
    prev_hash = "0" * 64
    bal_by_c: dict[str, int] = {}
    for e in ledger:
        detail = json.loads(e["detail_json"])
        body = {"contestant": e["contestant"], "delta": e["delta"],
                "balance_after": e["balance_after"], "kind": e["kind"], "detail": detail,
                "prev_hash": e["prev_hash"], "created_at": e["created_at"]}
        calc = digest_obj(body)
        if e["prev_hash"] != prev_hash or e["entry_hash"] != calc or e["entry_id"] != calc[:32]:
            errors.append("自测积分账本哈希链断裂于 seq=%s" % e["seq"])
        prev_hash = e["entry_hash"]
        bal_by_c[e["contestant"]] = bal_by_c.get(e["contestant"], 0) + e["delta"]
        if bal_by_c[e["contestant"]] != e["balance_after"]:
            errors.append("自测积分账本余额滚动不一致于 seq=%s" % e["seq"])
    for cid in bal_by_c:
        st = store.budget_status(cid)
        if st["balance"] != bal_by_c[cid]:
            errors.append("自测预算余额与账本累计不一致：%s" % cid)
    mirror = Path(store.record_base) / "selftest-ledger.json"
    if mirror.is_file():
        try:
            mdata = read_json(mirror)
            mrows = mdata.get("entries", [])
            if digest_obj(mrows) != mdata.get("ledger_sha256") or len(mrows) != len(ledger):
                errors.append("selftest-ledger.json 镜像与 SQLite 账本不一致或哈希不符")
        except Exception as e:  # noqa: BLE001
            errors.append("selftest-ledger.json 镜像解析失败：%s" % e)

    return {"ok": not errors, "errors": errors, "checked": {
        "freezes": checked_freezes, "batches": checked_batches, "files": checked_files,
        "matches": checked_matches, "scores": len(scores), "ledger_entries": len(ledger)}}
