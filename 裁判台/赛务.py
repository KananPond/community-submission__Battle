#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""Firefight · 赛务（M7 上下半场完整后端）。

目录约定：比赛根目录 <root>/ 下放各选手工作区 <ws>/（目录名如 firefight@<model-name>），
选手代码在 <ws>/workspace/ 里：
  · 模板入口 workspace/bot/main.go（也可把全部 package main 源码放进 workspace/submission/）；
  · 可选自定义编制 workspace/orbat.json 或源码目录里的 orbat.json；
  · 引擎本地副本在 workspace/arena/（含 go.mod / cmd / internal / Maps / tournament），
    供选手本地自检与跑局使用。

计时与收卷：
  · 上半场（half=1）和下半场（half=2）各有一套独立计时状态机，全部持久化在 <ws>/.赛务.json，
    关闭裁判台重开可续上，支持开始 / 暂停 / 继续 / 超时自动收卷 / 手动收卷。
  · 收卷会把源码和 orbat.json 冻结复制到 <ws>/submissions/half<N>/，并计算目录树 SHA-256。
    正式比赛只认这份冻结快照，不再读取工作区里的活代码。
"""

from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
import sys
import time
from pathlib import Path

APP_DIR = Path(__file__).resolve().parent
if str(APP_DIR) not in sys.path:
    sys.path.insert(0, str(APP_DIR))

import tournament_store as tstore  # noqa: E402


class NotReady(Exception):
    """前置条件未满足（例如包没铺好、上半场榜未冻结、下半场尚未发卷）。"""


REPO_ROOT = APP_DIR.parent
ENGINE = Path(os.environ.get("FIREFIGHT_ENGINE", str(REPO_ROOT / "Dev" / "Src_go"))).resolve()
RULES_SRC = ENGINE.parent / "Docs" / "RULES.md"
PKG_SRC = ENGINE / "workspace"
STAGE_ROOT = ENGINE / "workspace" / "_contestants"


def m7_config() -> dict:
    defaults = {
        "half1_limit_min": 120, "half1_target_min": 90,
        "half2_limit_min": 60, "half2_target_min": 45,
        "official_turns": 60, "default_maps_count": 3, "base_seed": 20261223,
        "score_weights": {"w1": 0.8, "w2": 0.2},
        "single_contestant_baselines": ["baseline@medium", "baseline@strong"],
        "selftest": {
            "max_points": 2400, "min_points": 1200, "turns_per_point": 5,
            "default_turns": 60, "default_games": 2, "max_turns": 300,
            "max_games_per_opponent": 20, "max_total_games_per_run": 60,
            "game_timeout_seconds": 900,
        },
    }
    try:
        raw = json.loads((ENGINE / "tournament" / "config.json").read_text(encoding="utf-8"))
        got = raw.get("m7") or {}
        for k, v in got.items():
            if isinstance(v, dict) and isinstance(defaults.get(k), dict):
                merged = dict(defaults[k], **v)
                defaults[k] = merged
            else:
                defaults[k] = v
    except Exception:  # noqa: BLE001
        pass
    env1 = os.environ.get("FIREFIGHT_TIME_LIMIT_MIN")
    env2 = os.environ.get("FIREFIGHT_HALF2_TIME_LIMIT_MIN")
    if env1:
        defaults["half1_limit_min"] = float(env1)
    if env2:
        defaults["half2_limit_min"] = float(env2)
    return defaults


_M7 = m7_config()
TARGET_MIN = float(_M7["half1_target_min"])
LIMIT_MIN = float(_M7["half1_limit_min"])
LIMIT_SEC = LIMIT_MIN * 60.0
HALF_TARGET_MIN = {1: float(_M7["half1_target_min"]), 2: float(_M7["half2_target_min"])}
HALF_LIMIT_MIN = {1: float(_M7["half1_limit_min"]), 2: float(_M7["half2_limit_min"])}

STATE_FILE = ".赛务.json"
SUBMISSIONS_DIR = "submissions"
PKG_DIR = "workspace"

KEY_ITEMS = [
    "go.mod",
    "internal/protocol",
    "bot/main.go",
    "maps",
    "README.md",
    "RULES.md",
    "prompt.md",
    "arena/go.mod",
]

LOCAL_RUN_BAT = r"""@echo off
rem Pure ASCII launcher; builds the local engine copy and runs a quick check.
setlocal
chcp 65001 >nul
cd /d "%~dp0"
where go >nul 2>nul || (echo [firefight] Go not found in PATH & exit /b 1)
echo [1/3] Building local arena...
pushd arena
go build -o arena.exe ./cmd/arena || (popd & exit /b 1)
popd
echo [2/3] Building your bot...
go build -o mybot.exe ./bot || exit /b 1
echo [3/3] Running 20-turn local match + replay viewer...
arena\arena.exe run --map-dir arena\Maps --map d01-demerthin --bot-blue "%CD%\mybot.exe" --turns 20 --record replays\local.json
arena\arena.exe replay --in replays\local.json --html replays\local.html --verify
echo Done. Replay viewer: replays\local.html
endlocal
"""


def rules_version() -> str:
    try:
        head = RULES_SRC.read_text(encoding="utf-8", errors="replace").splitlines()[:5]
        m = re.search(r"v\d+(?:\.\d+)*", "\n".join(head))
        if m:
            return m.group(0)
    except OSError:
        pass
    return "草案"


def _norm_half(half: int | str | None) -> int:
    h = int(half or 1)
    if h not in (1, 2):
        raise ValueError("半场必须是 1（上半场）或 2（下半场），收到 %r" % half)
    return h


# ---------------------------------------------------------------- 目录与文件检查
def write_posix_script(path: Path, content: str) -> None:
    """写 LF 换行、带可执行权限的脚本（在 Windows 生成选手包时也预先设置 POSIX 模式）。"""
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content, encoding="utf-8", newline="\n")
    try:
        path.chmod(0o755)
    except OSError:
        pass


def pkg_dir(ws: Path) -> Path:
    ws = Path(ws)
    sub = ws / PKG_DIR
    if sub.is_dir() and any((sub / x).exists()
                            for x in ("bot", "maps", "go.mod", "submission", "arena")):
        return sub
    if any((ws / x).exists() for x in ("bot", "maps", "go.mod")):
        return ws
    return sub


def _read_main_go(d: Path) -> bool:
    if not d.is_dir():
        return False
    for f in sorted(d.glob("*.go")):
        if f.name.endswith("_test.go"):
            continue
        try:
            text = f.read_text(encoding="utf-8", errors="replace")[:1 << 16]
        except OSError:
            continue
        if "package main" in text and "func main(" in text:
            return True
    return False


def main_source_dir(ws: Path):
    """返回 (源码目录, 入口文件名)：优先 workspace/submission，再退到 workspace/bot。"""
    ws = Path(ws)
    pkg = pkg_dir(ws)
    cands = [pkg / "submission", pkg / "bot", ws / "submission", ws / "bot", pkg, ws]
    seen = set()
    for c in cands:
        try:
            key = str(c.resolve())
        except OSError:
            key = str(c)
        if key in seen:
            continue
        seen.add(key)
        if not _read_main_go(c):
            continue
        entry = ""
        for f in sorted(c.glob("*.go")):
            if f.name.endswith("_test.go"):
                continue
            try:
                text = f.read_text(encoding="utf-8", errors="replace")[:1 << 16]
            except OSError:
                continue
            if "package main" in text and "func main(" in text:
                entry = f.name
                break
        return c, entry
    return None, None


def source_rel(ws: Path) -> str | None:
    src, _ = main_source_dir(ws)
    if src is None:
        return None
    pkg = pkg_dir(ws)
    for base in (pkg, Path(ws)):
        try:
            return src.relative_to(base).as_posix()
        except ValueError:
            continue
    return src.name


def find_orbat_file(ws: Path, src_dir: Path | None = None) -> Path | None:
    pkg = pkg_dir(ws)
    src_dir = src_dir or main_source_dir(ws)[0]
    cands = ([src_dir / "orbat.json"] if src_dir else []) + [
        pkg / "orbat.json", Path(ws) / "orbat.json", pkg / "submission" / "orbat.json"]
    for c in cands:
        if c and c.is_file():
            return c
    return None


def find_deployment_file(ws: Path, src_dir: Path | None = None) -> Path | None:
    """赛前自选初始部署 deployment.json（放在源码目录或包根目录）。"""
    pkg = pkg_dir(ws)
    src_dir = src_dir or main_source_dir(ws)[0]
    cands = ([src_dir / "deployment.json"] if src_dir else []) + [
        pkg / "deployment.json", Path(ws) / "deployment.json", pkg / "submission" / "deployment.json"]
    for c in cands:
        if c and c.is_file():
            return c
    return None


def orbat_country(orbat_path: Path | None, default: str = "CN") -> str:
    if orbat_path and Path(orbat_path).is_file():
        try:
            d = json.loads(Path(orbat_path).read_text(encoding="utf-8"))
            c = str(d.get("country") or "").strip().upper()
            if c in ("CN", "US", "RU"):
                return c
        except Exception:  # noqa: BLE001
            pass
    return default


def prompt_path(ws: Path, half: int = 1) -> Path:
    pkg = pkg_dir(Path(ws))
    if _norm_half(half) == 2:
        p = pkg / "prompt-half2.md"
        return p if p.is_file() else pkg / "prompt.md"
    p = pkg / "prompt.md"
    if p.is_file():
        return p
    alt = Path(ws) / "prompt.md"
    return alt if alt.is_file() else p


def _copy_tree_filtered(src: Path, dst: Path, skip_names=(), skip_suffix=()) -> int:
    count = 0
    if not src.is_dir():
        return 0
    dst.mkdir(parents=True, exist_ok=True)
    for p in src.rglob("*"):
        rel = p.relative_to(src)
        if any(part in ("__pycache__", ".git", "_contestants") or part in skip_names for part in rel.parts):
            continue
        if p.is_dir():
            continue
        if skip_suffix and any(str(rel).endswith(s) for s in skip_suffix):
            continue
        target = dst / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        # 引擎源码每次发卷刷新；只覆盖 dst 里由引擎拥有的文件，不动选手代码目录
        shutil.copy2(p, target)
        count += 1
    return count


def _sync_engine_pkg(pkg: Path) -> list[str]:
    copied = []
    # workspace 根模块：让 bot/main.go 直接 import firefight/internal/protocol
    if not (pkg / "go.mod").exists():
        shutil.copy2(ENGINE / "go.mod", pkg / "go.mod")
        copied.append("go.mod")
    n = _copy_tree_filtered(ENGINE / "internal", pkg / "internal", skip_suffix=("_test.go",))
    if n:
        copied.append("internal/（协议与数据类型）")
    # arena/ 完整引擎副本（供本地跑局与 arena replay 回放器使用）
    arena_dst = pkg / "arena"
    arena_dst.mkdir(parents=True, exist_ok=True)
    for sub in ("cmd", "internal", "tournament"):
        _copy_tree_filtered(ENGINE / sub, arena_dst / sub, skip_names=("workspace",),
                            skip_suffix=("_test.go",))
    _copy_tree_filtered(ENGINE / "Maps", arena_dst / "Maps", skip_suffix=(".svg",))
    shutil.copy2(ENGINE / "go.mod", arena_dst / "go.mod")
    copied.append("arena/（引擎副本已刷新）")
    return copied


def prompt_text(ws: Path, half: int = 1) -> str:
    label = Path(ws).name
    if _norm_half(half) == 2:
        return build_half2_prompt(ws, label)
    return (
        "# 火力战（firefight）· 上半场参赛任务\n\n"
        "你是选手 **%s**。你的任务是用 Go 编写一个营级战术指挥 bot（不是亲自下场打游戏，而是写一个程序与引擎通信）。\n\n"
        "## 工作区与交付位置\n"
        "- 当前目录即选手包 `workspace/`。入口模板：`bot/main.go`（stdin/stdout 逐行 JSON，协议 v2）。\n"
        "- 你可以直接修改 `bot/main.go`（连同同目录辅助 `.go` 文件），或把所有 `package main` 的 `.go` 文件放进 `submission/`。\n"
        "- 可选自定义编制：在 `orbat.json`（放在源码目录或包根目录）中按 R-6.2 编写并通过校验。\n"
        "- 规则书：`RULES.md`（v0.12 草案）；装备与协议类型见 `internal/protocol/`。\n"
        "- 本地引擎在 `arena/`，5 张调试图在 `maps/`。根目录 `本地对局.sh`（Linux/macOS）或 `本地对局.cmd`（Windows）可一键编译、自测并生成回放 HTML。\n\n"
        "## 硬约束\n"
        "1. bot 必须实现「每读一行 State，回一行 Orders」（无命令也回 `{\"orders\":[]}`），不许打印非 JSON 内容到 stdout。\n"
        "2. 回合预算与超时由引擎裁决（单回合默认限时见 RULES R-3 / R-8），超时会被杀进程并按空命令处理。\n"
        "3. 上半场比赛前，裁判会执行收卷封存：冻结后 `bot`/`submission` 的后续改动不再计入上半场成绩。\n"
        "4. **上半场排名将决定你在下半场本地对战平台能拿到的自测积分（名次越靠前积分越多）**。全力打好上半场。\n"
        "5. 上半场结束后，你会拿到上半场排名（S 小系列场均分榜），并在下半场获得优化时间与一笔按排名分配的自测积分；"
        "下半场你可以在本地对战平台自选「上半场其他模型的 bot」作为对手、指定单局回合数进行自测。\n\n"
        "## 推演想定与初始区域自选部署（赛前交 deployment.json）\n"
        "每张地图都绑定了一份参考真实冷战作战计划与真实地理制定的**推演想定**（地图 JSON 的 `scenario` 字段，"
        "并在 SVG 地图上画出了蓝/红初始区域多边形），剧本分四类：\n"
        "- `contested` 争夺剧本：双方相向争夺要点，目标初始中立，沿用 R-7.2 胜负判定。\n"
        "- `attack_defense` 攻守剧本、`counterattack` 反击剧本、`breakthrough` 突破-阻截剧本："
        "有明确攻方与守方/阻截方，目标初始归属与胜负按想定的 `win_condition` 判定（例如攻方终局须控制核心目标且控制 ≥4 个目标，"
        "否则判守方胜；V5 全歼等仍可即时获胜）。想定的 `task_brief.blue` / `task_brief.red` 是双方任务简报。\n\n"
        "**初始区域是画在地图上的多边形，由你在赛前通过 `deployment.json` 自选每个单位的初始位置**：\n"
        "1. 用 `arena scenario` 查看某张图的想定、初始区域多边形与本方单位 ID 列表（用 `--orbat-blue` 传入你的编制）：\n"
        "   `cd arena && go run ./cmd/arena scenario --map c01-burghaun --map-dir Maps`（`-o arena.exe ./cmd/arena` 编译后直接用亦可）。\n"
        "2. 在源码目录或包根目录放置 `deployment.json`（格式见 `deployment.example.json`）：\n"
        "   单方格式 `{\"version\":1,\"map_id\":\"c01-burghaun\",\"deployments\":{\"<单位ID>\":[col,row]}}`；\n"
        "   多地图用 `{\"version\":1,\"maps\":{\"c01-burghaun\":{\"blue\":{\"u1\":[c,r]}},\"c02-langenschwarz\":{...}}}}`。\n"
        "   **提示**：单位 key 优先写 `orbat.json` 里的**不带 b-/r- 前缀的单位 id**；蓝/红初始区域并不相同，"
        "推荐按 `blue` / `red` 分块（或 `maps` 按图区分）分别给出坐标。带 `\"side\":\"blue\"` 的单方文件不会套到红方，"
        "绑定其他地图的条目在本图回退默认摆位。\n"
        "3. 引擎校验：每个指定格必须在**本方初始区域多边形内**、地形可通行（不能下水/进禁入建筑）、同格堆叠不超过 3。"
        "**未列出的单位（或不交 deployment.json）由引擎在初始区域内按兵种深度自动摆位**，保证比赛一定能跑。\n"
        "4. 赛前自检部署文件：把 `--deployment deployment.json`（或 `--deployment-blue`/`--deployment-red`）加给 `arena scenario`，"
        "返回 `ok:true` 即合法，报错会写明哪个单位坐标越区或不可通行。\n"
        % label
    )


def build_half2_prompt(ws: Path, label: str, briefing_extra: str = "") -> str:
    cfg = m7_config()
    w = cfg["score_weights"]
    st = cfg["selftest"]
    p = pkg_dir(ws)
    return (
        "# 火力战（firefight）· 下半场优化任务\n\n"
        "你是选手 **%s**。上半场已结束并封存，现在进入下半场优化。\n\n"
        "## 下半场你能拿到的输入\n"
        "1. **上半场排名与分数**：见本目录 `HALF1-RESULT.md` / `half1-standings.json`（半场得分 S = 小系列场均分："
        "每个同图换边小系列按 R-1.5 定胜负，胜 1 / 平 0.5 / 负 0，再对所有小系列取平均）。\n"
        "2. **本地对战平台与一笔自测积分**：平台入口在本目录 `platform/`（Windows 用 `对战平台.cmd`，Linux/macOS 用 `./对战平台.sh`）。"
        "你的自测积分由上半场排名决定（第 1 名 %d 分，末名 %d 分线性插值）。\n"
        "   - **比赛对象**：上半场其他模型的封存 bot（冻结版本，不随对方下半场修改而变）。\n"
        "   - **你可指定**：交战对手（一个/多个/全部）、轮次（= 单局游戏回合数 `--turns`）、每个对手打几局（`--games`，默认 2 局换边）、地图（`--maps`）。\n"
        "   - **积分扣费**：每开始 1 局自测扣除 `max(1, ceil(turns / %d))` 积分；余额不足时不会开始下一局。"
        "自测成绩只供你参考，**绝不计入正式成绩**。\n"
        "   - **返回内容**：每次自测返回全程结果（每场胜负、判定码、R-7.4 各项得分、剩余战力、逐回合摘要）"
        "以及选手包回放器可直接读取的回放 JSON（`replays/*.json`，用 `arena/arena replay`（Windows 为 `arena/arena.exe`）`--in ... --html ...` 打开）。\n"
        "   - **两种模式**：调试模式 `--debug` 会拉起本地 WebUI（仅 127.0.0.1）；正式自测走纯 CLI。\n"
        "   - 常用命令：\n"
        "     - `python platform/platform.py status`（查积分余额）\n"
        "     - `python platform/platform.py opponents`（列可挑战的上半场对手）\n"
        "     - `python platform/platform.py match --opponent all --turns %d --games 2`（纯 CLI 跑一轮自测）\n"
        "     - `python platform/platform.py serve --debug --port 0`（启动调试 WebUI，打印访问地址）\n\n"
        "## 正式成绩怎么算\n"
        "- 所有选手下半场都收卷后，进行下半场终稿互打（循环赛 × 同图换边两局），得下半场小系列场均分 `S下`。\n"
        "- 进步指数 `D = S下 − S上`（可正可负）。最终总分 `= %.2f × S下 + %.2f × (S下 − S上)`。\n"
        "  也就是说：**既要下半场打得更好，也要比上半场进步；单纯吃上半场老本不够。**\n\n"
        "## 交付与纪律\n"
        "- 改代码位置不变：`bot/main.go`（或 `submission/`），可选 `orbat.json` 修改需重新通过 R-6.2 校验。\n"
        "- 下半场同样有独立编码计时窗口（默认 %d 分钟目标 / %d 分钟强制收卷），收卷后冻结封存。\n"
        "- **在所有选手下半场都完成收卷之前，正式下半场无法开赛**；裁判可按单个模型切片分别跑你的下半场正式对局。\n"
        "%s"
        % (label, st["max_points"], st["min_points"], st["turns_per_point"],
           st["default_turns"], float(w["w1"]), float(w["w2"]),
           int(HALF_TARGET_MIN[2]), int(HALF_LIMIT_MIN[2]), briefing_extra)
    )


def check_package(ws: Path) -> dict:
    ws = Path(ws)
    pkg = pkg_dir(ws)
    missing = [item for item in KEY_ITEMS if not (pkg / item).exists()]
    src, entry = main_source_dir(ws)
    submission = None
    if src is not None:
        rel = source_rel(ws) or "."
        submission = "%s/%s" % (rel, entry) if entry else rel
    issued = (pkg / "bot" / "main.go").is_file() and (pkg / "maps").is_dir()
    is_tmpl = submission_is_template(ws)
    return {
        "missing": missing,
        "submission": submission,
        "is_template": is_tmpl,
        "issued": issued,
        "ready": (not missing) and src is not None,
    }


def submission_is_template(ws: Path) -> bool:
    ws = Path(ws)
    src, entry = main_source_dir(ws)
    tmpl = ENGINE / "workspace" / "bot" / "main.go"
    if src is None or not tmpl.is_file():
        return False
    files = [f for f in src.glob("*.go") if not f.name.endswith("_test.go")]
    if len(files) != 1:
        return False
    try:
        return (src / entry).read_bytes() == tmpl.read_bytes() or files[0].read_bytes() == tmpl.read_bytes()
    except OSError:
        return False


# ---------------------------------------------------------------- 状态持久化与计时
def record_path(ws: Path) -> Path:
    return Path(ws) / STATE_FILE


def load(ws: Path) -> dict:
    try:
        d = json.loads(record_path(ws).read_text(encoding="utf-8"))
        return d if isinstance(d, dict) else {}
    except (OSError, ValueError):
        return {}


def save(ws: Path, data: dict) -> None:
    p = record_path(ws)
    tmp = p.with_name(p.name + ".tmp")
    tmp.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp, p)


def _half_rec(rec: dict, half: int, create: bool = False) -> dict:
    halves = rec.setdefault("halves", {})
    key = str(half)
    if key not in halves:
        if not create:
            return {}
        halves[key] = {}
    return halves[key]


def active_half(ws: Path) -> int:
    return _norm_half(load(ws).get("active_half", 1))


def set_active_half(ws: Path, half: int) -> None:
    rec = load(ws)
    rec["active_half"] = _norm_half(half)
    save(ws, rec)


def elapsed_seconds(ws: Path, half: int | None = None) -> float:
    rec = load(ws)
    h = _norm_half(half or rec.get("active_half", 1))
    hr = _half_rec(rec, h)
    started = hr.get("started_at")
    if not isinstance(started, (int, float)):
        return 0.0
    end = hr.get("paused_at") if isinstance(hr.get("paused_at"), (int, float)) else time.time()
    return max(0.0, end - float(started) - float(hr.get("paused_seconds", 0.0)))


def half_freeze_dir(ws: Path, half: int) -> Path:
    return Path(ws) / SUBMISSIONS_DIR / ("half%d" % _norm_half(half))


def half_freeze_info(ws: Path, half: int) -> dict | None:
    rec = load(ws)
    f = _half_rec(rec, _norm_half(half)).get("frozen")
    if isinstance(f, dict) and f.get("tree_sha256"):
        return f
    p = half_freeze_dir(ws, half) / "交卷记录.json"
    if p.is_file():
        try:
            f = json.loads(p.read_text(encoding="utf-8"))
            if f.get("tree_sha256"):
                return f
        except Exception:  # noqa: BLE001
            pass
    return None


def status(ws: Path, half: int | None = None) -> dict:
    ws = Path(ws)
    rec = load(ws)
    h = _norm_half(half or rec.get("active_half", 1))
    hr = _half_rec(rec, h)
    target = float(hr.get("target_min", HALF_TARGET_MIN[h]))
    limit = float(hr.get("limit_min", HALF_LIMIT_MIN[h]))
    used = elapsed_seconds(ws, h) / 60.0
    started = isinstance(hr.get("started_at"), (int, float))
    paused = isinstance(hr.get("paused_at"), (int, float))
    frozen = hr.get("frozen") if isinstance(hr.get("frozen"), dict) else None
    if not started and frozen:
        state = "已收卷"
    elif frozen:
        state = "已收卷"
    elif not started:
        state = "未开赛"
    elif paused:
        state = "已暂停"
    elif used >= limit:
        state = "已超时（待收卷）"
    else:
        state = "进行中"
    return {
        "half": h, "state": state, "used_min": round(used, 2),
        "left_min": round(max(0.0, limit - used), 2), "limit_min": limit, "target_min": target,
        "frozen": frozen, "has_submission": main_source_dir(ws)[0] is not None,
        "issued": bool(hr.get("issued")) or (pkg_dir(ws) / "bot" / "main.go").is_file(),
    }


def describe(ws: Path, half: int | None = None) -> str:
    st = status(ws, half)
    tag = "上半场" if st["half"] == 1 else "下半场"
    f = st["frozen"]
    if f:
        return "%s已收卷（用 %.1f 分钟%s）" % (tag, f.get("used_minutes", 0), "" if f.get("accepted") else "，超时不计")
    if st["state"] == "未开赛":
        return "%s未开赛" % tag
    if st["state"] == "已暂停":
        return "%s暂停（%.1f/%d 分钟）" % (tag, st["used_min"], int(st["limit_min"]))
    if st["state"].startswith("已超时"):
        return "%s已到点待收卷" % tag
    return "%s %.1f/%d 分钟" % (tag, st["used_min"], int(st["limit_min"]))


# ---------------------------------------------------------------- 发卷 / 计时 / 收卷
def issue(ws: Path, half: int = 1, briefing_extra: str = "") -> list:
    """发卷。half=1 铺基础选手包；half=2 刷新引擎与下半场简报、平台入口（保留选手代码）。"""
    ws = Path(ws)
    h = _norm_half(half)
    if h == 2 and not half_freeze_info(ws, 1):
        raise NotReady("尚未找到该模型的上半场收卷封存记录，不能发下半场卷。")
    pkg = pkg_dir(ws)
    pkg.mkdir(parents=True, exist_ok=True)
    for sub in ("bot", "submission", "replays", "maps"):
        (pkg / sub).mkdir(parents=True, exist_ok=True)

    got = []
    if h == 1:
        # bot 模板只补缺，绝不覆盖选手已写的代码
        if not (pkg / "bot" / "main.go").exists():
            shutil.copy2(PKG_SRC / "bot" / "main.go", pkg / "bot" / "main.go")
            got.append("bot/main.go（模板）")
        _copy_tree_filtered(PKG_SRC / "maps", pkg / "maps", skip_suffix=(".svg",))
        got.append("maps/（5 张调试图）")
    else:
        # 下半场保留选手当前代码，只同步 README 说明与平台说明
        shutil.copy2(PKG_SRC / "README.md", pkg / "README-engine.md")
        got.append("README-engine.md")

    got.extend(_sync_engine_pkg(pkg))
    shutil.copy2(RULES_SRC, pkg / "RULES.md")
    (pkg / "README.md").write_text(
        "# 选手包 workspace（M7 上下半场）\n\n"
        "- 直接修改 `bot/main.go`（可在同目录加 `.go` 文件），或把所有 `package main` 源码放到 `submission/`。\n"
        "- 可选自定义编制：`orbat.json`（放在源码目录或包根目录）。\n"
        "- **可选赛前自选部署**：`deployment.json`（放在源码目录或包根目录），把己方单位摆到想定初始区域多边形内的自选坐标；"
        "不交则引擎在初始区域内自动摆位。先用 `arena scenario` 查区域与单位 ID，参考 `deployment.example.json`。\n"
        "- 规则见 `RULES.md`；本地引擎在 `arena/`（地图与想定在 `arena/Maps/`）。\n"
        "- 一键自检并打一局：Windows 双击 `本地对局.cmd`；Linux/macOS 执行 `./本地对局.sh`（也可 `bash 本地对局.sh`），生成 `replays/local.json` 与 `replays/local.html`。\n"
        "- 下半场本地对战平台在 `platform/`（见 `prompt-half2.md`）。\n", encoding="utf-8")
    tstore.write_json_atomic(pkg / "deployment.example.json", {
        "_comment": "示例文件（不会被自动读取）：复制为 deployment.json 后改坐标与单位 ID。也可用单方格式 {\"version\":1,\"map_id\":\"c01-burghaun\",\"deployments\":{\"<单位id>\":[c,r]}}。建议用 orbat.json 中不带 b-/r- 前缀的单位 id。",
        "version": 1,
        "maps": {
            "c01-burghaun": {
                "blue": {"<蓝方单位id1>": [22, 58], "<蓝方单位id2>": [26, 60]},
                "red": {"<红方单位id1>": [118, 86]},
            },
        },
    })
    (pkg / "本地对局.cmd").write_text(LOCAL_RUN_BAT, encoding="ascii", newline="\r\n")
    write_posix_script(pkg / "本地对局.sh", (PKG_SRC / "本地对局.sh").read_text(encoding="utf-8"))
    got.append("本地对局.sh（Linux/macOS）")
    prompt_md = prompt_text(ws, h)
    if h == 1:
        (pkg / "prompt.md").write_text(prompt_md, encoding="utf-8")
        got.append("prompt.md")
    else:
        (pkg / "prompt-half2.md").write_text(prompt_md + ("\n" + briefing_extra if briefing_extra else ""),
                                           encoding="utf-8")
        got.append("prompt-half2.md")

    rec = load(ws)
    hr = _half_rec(rec, h, create=True)
    hr["issued"] = True
    hr["issued_at"] = time.time()
    if not rec.get("active_half"):
        rec["active_half"] = h
    save(ws, rec)
    return got


def issue_half2_with_briefing(ws: Path, platform_cfg: dict, briefing_md: str,
                             standings_files: dict[str, str]) -> list:
    """裁判台生成上半场榜后调用的下半场发卷：复制榜文件、写平台配置与启动器。"""
    ws = Path(ws)
    got = issue(ws, half=2, briefing_extra=briefing_md)
    pkg = pkg_dir(ws)
    for name, content in standings_files.items():
        (pkg / name).write_text(content, encoding="utf-8")
        got.append(name)
    (pkg / "HALF1-RESULT.md").write_text(briefing_md, encoding="utf-8")
    pdir = pkg / "platform"
    pdir.mkdir(parents=True, exist_ok=True)
    tstore.write_json_atomic(pdir / "platform-config.json", platform_cfg)

    wrapper = (
        "#!/usr/bin/env python3\n"
        "# -*- coding: utf-8 -*-\n"
        "\"\"\"本地对战平台包装器：转发到裁判机上的 arena_platform.py。\"\"\"\n"
        "import runpy, sys\n"
        "from pathlib import Path\n"
        "target = Path(__file__).resolve().parent / 'platform-config.json'\n"
        "import json\n"
        "cfg = json.loads(target.read_text(encoding='utf-8'))\n"
        "script = cfg['platform_script']\n"
        "sys.argv = [script, '--config', str(target)] + sys.argv[1:]\n"
        "runpy.run_path(script, run_name='__main__')\n"
    )
    write_posix_script(pdir / "platform.py", wrapper)
    cmd = (
        "@echo off\r\n"
        "setlocal\r\n"
        "chcp 65001 >nul\r\n"
        "python -X utf8 \"%~dp0platform\\platform.py\" %*\r\n"
        "if errorlevel 1 exit /b %errorlevel%\r\n"
        "endlocal\r\n"
    )
    # 注意：%errorlevel% 在括号块外安全；上面无括号块。
    (pkg / "对战平台.cmd").write_bytes(cmd.encode("ascii"))
    sh = (
        "#!/usr/bin/env bash\n"
        "set -euo pipefail\n"
        "export PYTHONUTF8=1\n"
        "DIR=\"$(cd -- \"$(dirname -- \"${BASH_SOURCE[0]}\")\" && pwd)\"\n"
        "PY=\"${PYTHON_BIN:-python3}\"\n"
        "if ! command -v \"$PY\" >/dev/null 2>&1; then PY=python; fi\n"
        "exec \"$PY\" -X utf8 \"$DIR/platform/platform.py\" \"$@\"\n"
    )
    write_posix_script(pkg / "对战平台.sh", sh)
    got.append("对战平台.sh（Linux/macOS）")
    got.append("platform/（本地对战平台 CLI + debug WebUI）")
    rec = load(ws)
    rec["active_half"] = 2
    save(ws, rec)
    return got


def start(ws: Path, half: int = 1, target_min: float | None = None, limit_min: float | None = None) -> None:
    ws = Path(ws)
    h = _norm_half(half)
    if h == 2 and not half_freeze_info(ws, 1):
        raise NotReady("该选手尚未完成上半场收卷封存，不能开始下半场计时。")
    chk = check_package(ws)
    if not chk["ready"]:
        raise NotReady("选手包不完整：%s" % "、".join(chk["missing"] or ["没有可编译入口"]))
    rec = load(ws)
    hr = _half_rec(rec, h, create=True)
    now = time.time()
    if hr.get("frozen"):
        raise NotReady("第 %d 半场已收卷封存，不能重新计时（如需重赛请先由裁判显式重置该半场）。" % h)
    if isinstance(hr.get("started_at"), (int, float)):
        raise NotReady("第 %d 半场计时已经开始，重复点击开始不会重置计时；暂停后请使用继续。" % h)
    hr.update({
        "started_at": now, "paused_at": None, "paused_seconds": 0.0,
        "target_min": float(target_min or HALF_TARGET_MIN[h]),
        "limit_min": float(limit_min or HALF_LIMIT_MIN[h]),
        "starts": int(hr.get("starts", 0)) + 1,
    })
    rec["active_half"] = h
    save(ws, rec)


def pause(ws: Path, note: str = "", half: int = 1) -> None:
    ws = Path(ws)
    h = _norm_half(half)
    rec = load(ws)
    hr = _half_rec(rec, h, create=True)
    if not isinstance(hr.get("started_at"), (int, float)) or isinstance(hr.get("paused_at"), (int, float)):
        return
    now = time.time()
    hr["paused_at"] = now
    hr.setdefault("pauses", []).append({"at": now, "note": note})
    save(ws, rec)


def resume(ws: Path, half: int = 1) -> None:
    ws = Path(ws)
    h = _norm_half(half)
    rec = load(ws)
    hr = _half_rec(rec, h, create=True)
    paused_at = hr.get("paused_at")
    if not isinstance(paused_at, (int, float)):
        return
    now = time.time()
    hr["paused_seconds"] = float(hr.get("paused_seconds", 0.0)) + (now - float(paused_at))
    hr["paused_at"] = None
    save(ws, rec)


def reset_half_timer(ws: Path, half: int) -> None:
    """裁判显式解除某半场的收卷冻结以便重赛/重新计时（旧快照留档但不再作为有效封卷）。"""
    h = _norm_half(half)
    rec = load(ws)
    hr = _half_rec(rec, h, create=True)
    hr.pop("frozen", None)
    hr["started_at"] = None
    hr["paused_at"] = None
    hr["paused_seconds"] = 0.0
    save(ws, rec)
    receipt = half_freeze_dir(ws, h) / "交卷记录.json"
    if receipt.is_file():
        archived = receipt.with_name("交卷记录.reset-%d.json" % time.time_ns())
        receipt.rename(archived)


def _copy_bot_source(src_dir: Path, dst_dir: Path) -> tuple[int, int]:
    """复制 bot 源码到冻结目录，返回 (文件数, 总字节数)。跳过测试文件与临时产物。"""
    count, total = 0, 0
    dst_dir.mkdir(parents=True, exist_ok=True)
    for p in sorted(src_dir.rglob("*")):
        if not p.is_file():
            continue
        rel = p.relative_to(src_dir)
        if any(part in ("__pycache__", ".git", "testdata", "bin") for part in rel.parts):
            continue
        if p.suffix not in (".go", ".json", ".toml", ".yaml", ".yml", ".txt"):
            continue
        if p.name.endswith("_test.go"):
            continue
        target = dst_dir / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(p, target)
        count += 1
        total += target.stat().st_size
    return count, total


def freeze(ws: Path, half: int = 1) -> dict:
    """收卷封存：冻结 bot 源码与 orbat.json 到 <ws>/submissions/halfN/，计算树 SHA-256 并写状态。"""
    ws = Path(ws)
    h = _norm_half(half)
    rec0 = load(ws)
    hr0 = _half_rec(rec0, h, create=True)
    if hr0.get("frozen"):
        raise NotReady("第 %d 半场已收卷封存；如需重赛请由裁判先显式重置该半场。" % h)
    used = elapsed_seconds(ws, h) / 60.0
    limit = float(hr0.get("limit_min", HALF_LIMIT_MIN[h]))
    src, entry = main_source_dir(ws)
    out = half_freeze_dir(ws, h)
    if out.exists():
        shutil.rmtree(out)
    out.mkdir(parents=True, exist_ok=True)
    code_dir = out / "src"
    frozen_at = time.time()

    info = {
        "half": h, "frozen_at": frozen_at, "used_minutes": round(used, 3),
        "limit_minutes": limit, "missing_submission": src is None,
        "is_template": submission_is_template(ws) if src else False,
        "accepted": src is not None and used <= limit + 1e-6,
    }
    if src is not None:
        nfiles, nbytes = _copy_bot_source(src, code_dir)
        orbat_src = find_orbat_file(ws, src)
        orbat_dst = None
        orbat_sha = None
        country = orbat_country(orbat_src, "CN")
        if orbat_src is not None:
            # 放进 code_dir（即快照根）后再算 tree_sha：改编制必须改变冻结哈希与 match_key。
            orbat_dst = code_dir / "orbat.json"
            if orbat_src.resolve() != orbat_dst.resolve():
                shutil.copy2(orbat_src, orbat_dst)
            orbat_sha = tstore.sha256_file(orbat_dst)
        # deployment.json（赛前自选部署）一并冻结进 code_dir，计入树哈希
        dep_src = find_deployment_file(ws, src)
        dep_dst = code_dir / "deployment.json"
        if dep_src is not None and dep_src.resolve() != dep_dst.resolve():
            shutil.copy2(dep_src, dep_dst)
        dep_info = None
        if dep_dst.is_file():
            try:
                json.loads(dep_dst.read_text(encoding="utf-8"))
                dep_info = tstore.sha256_file(dep_dst)
            except Exception as e:  # noqa: BLE001
                info["deployment_error"] = "deployment.json 不是合法 JSON：%s" % e
                info["accepted"] = False
        tsha = tstore.tree_digest(code_dir)
        info.update({
            "files": nfiles, "bytes": nbytes, "entry": entry,
            "source_rel": source_rel(ws), "sha256": tsha, "tree_sha256": tsha,
            "orbat_sha256": orbat_sha, "orbat_file": "orbat.json" if orbat_dst else None,
            "deployment_sha256": dep_info, "deployment_file": "deployment.json" if dep_info else None,
            "country": country, "dir": str(out), "code_dir": str(code_dir),
        })
        meta_sha = tstore.write_json_atomic(out / "交卷记录.json", info)
        info["record_sha256"] = meta_sha
    else:
        tstore.write_json_atomic(out / "交卷记录.json", info)

    rec = load(ws)
    hr = _half_rec(rec, h, create=True)
    hr["frozen"] = info
    if isinstance(hr.get("started_at"), (int, float)) and not isinstance(hr.get("paused_at"), (int, float)):
        hr["paused_at"] = frozen_at  # 收卷即停表，elapsed_seconds 不再随墙钟增长
    save(ws, rec)
    return info
