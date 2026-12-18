#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""Firefight · 赛务（框架版 / 接口骨架）。

只定义裁判台要用的接口和常量，运行逻辑全部留空：

  · NotReady —— 未实现时抛出，裁判台会显示成「框架版：后端未实现」；
  · 纯文件检查（pkg_dir / main_source_dir / check_package / prompt_path）已实现，
    因为界面要靠它把工作区列表和五步状态画出来；
  · 发卷、计时、收卷封存全是 TODO(后端)。

规则定稿后的实现顺序建议：
  1. issue()     按模板铺选手包 workspace/（KEY_ITEMS 逐项补齐，不覆盖已有文件）
  2. start/pause/resume + status  计时状态机（.赛务.json 落盘，关掉重开能续上）
  3. freeze()    收卷封存到 submissions/ + sha256 + 交卷记录.json
"""

from __future__ import annotations

import json
import os
import re
from pathlib import Path


class NotReady(Exception):
    """后端尚未实现的占位异常。"""


APP_DIR = Path(__file__).resolve().parent
REPO_ROOT = APP_DIR.parent


def _find_engine() -> Path:
    """定位引擎源码目录：环境变量 FIREFIGHT_ENGINE > 仓库 Dev/Src_go。"""
    env = os.environ.get("FIREFIGHT_ENGINE", "").strip()
    cands = [Path(env)] if env else []
    cands += [REPO_ROOT / "Dev" / "Src_go", APP_DIR / "engine"]
    for c in cands:
        try:
            if (c / "go.mod").is_file() and (c / "cmd" / "arena" / "main.go").is_file():
                return c.resolve()
        except OSError:
            continue
    return (REPO_ROOT / "Dev" / "Src_go").resolve()


ENGINE = _find_engine()
RULES_SRC = ENGINE.parent / "Docs" / "RULES.md"
STAGE_ROOT = ENGINE / "workspace" / "_contestants"

TARGET_MIN = 90
LIMIT_MIN = float(os.environ.get("FIREFIGHT_TIME_LIMIT_MIN", "120") or 120)
LIMIT_SEC = LIMIT_MIN * 60.0

STATE_FILE = ".赛务.json"
SUBMISSIONS_DIR = "submissions"
PKG_DIR = "workspace"

# 选手包里必须齐备的条目（展示给裁判看；缺任何一项自检不过）。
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


def rules_version() -> str:
    """读规则书标题里的版本号；读不到就标「草案」。"""
    try:
        head = RULES_SRC.read_text(encoding="utf-8", errors="replace").splitlines()[:5]
        m = re.search(r"v\d+(?:\.\d+)*", "\n".join(head))
        if m:
            return m.group(0)
    except OSError:
        pass
    return "草案"


# ---------------------------------------------------------------- 纯文件检查（已可用）
def pkg_dir(ws: Path) -> Path:
    """选手工作区里的选手包目录。

    标准布局：<工作区>/workspace/；也兼容直接把一个已有 workspace 当工作区传进来。
    """
    ws = Path(ws)
    sub = ws / PKG_DIR
    if sub.is_dir() and any((sub / x).exists()
                            for x in ("bot", "maps", "go.mod", "submission", "arena")):
        return sub
    if any((ws / x).exists() for x in ("bot", "maps", "go.mod")):
        return ws
    return sub


def _read_main_go(d: Path) -> bool:
    """目录里有可编译的 package main 入口吗（整文件扫，模板注释很长）。"""
    if not d.is_dir():
        return False
    for f in sorted(d.glob("*.go")):
        try:
            text = f.read_text(encoding="utf-8", errors="replace")[:1 << 16]
        except OSError:
            continue
        if "package main" in text and "func main(" in text:
            return True
    return False


def main_source_dir(ws: Path):
    """返回 (源码目录, 入口文件名)；没有则 (None, None)。

    支持把代码写在 submission/（推荐）或直接改模板 bot/main.go。
    """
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
    """可编译源码相对选手包的路径（给界面显示用）。"""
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


def prompt_path(ws: Path) -> Path:
    """prompt.md 的位置（可能还不存在，界面自己判断）。"""
    pkg = pkg_dir(Path(ws))
    p = pkg / "prompt.md"
    if p.is_file():
        return p
    alt = Path(ws) / "prompt.md"
    return alt if alt.is_file() else p


def check_package(ws: Path) -> dict:
    """选手包齐备程度（纯文件检查，可直接用）。"""
    ws = Path(ws)
    pkg = pkg_dir(ws)
    missing = [item for item in KEY_ITEMS if not (pkg / item).exists()]
    src, entry = main_source_dir(ws)
    submission = None
    if src is not None:
        rel = source_rel(ws) or "."
        submission = "%s/%s" % (rel, entry) if entry else rel
    issued = (pkg / "bot" / "main.go").is_file() and (pkg / "maps").is_dir()
    return {
        "missing": missing,
        "submission": submission,
        "is_template": False,          # TODO(后端)：与模板比对，判断是否原样未改
        "issued": issued,
        "ready": (not missing) and src is not None,
    }


# ---------------------------------------------------------------- 后端占位（TODO）
def issue(ws: Path) -> list:
    """TODO(后端)：发卷 —— 按模板把选手包铺进 workspace/，只补缺件不覆盖。"""
    raise NotReady("发卷（按模板铺选手包）")


def start(ws: Path):
    """TODO(后端)：开始编码计时，写 .赛务.json。"""
    raise NotReady("开始编码计时")


def pause(ws: Path, reason: str = ""):
    """TODO(后端)：暂停计时。"""
    raise NotReady("暂停计时")


def resume(ws: Path):
    """TODO(后端)：继续计时。"""
    raise NotReady("继续计时")


def freeze(ws: Path) -> dict:
    """TODO(后端)：收卷封存 —— 复制到 submissions/ 并记录 sha256/用时。

    返回值约定：{bytes, used_minutes, sha256, missing_submission, is_template}
    """
    raise NotReady("收卷封存")


def elapsed_seconds(ws: Path) -> float:
    """TODO(后端)：已用时间（扣除暂停）。"""
    return 0.0


def status(ws: Path) -> dict:
    """TODO(后端)：计时状态机。现在只读 .赛务.json 里的 state 字段。"""
    ws = Path(ws)
    st = {}
    p = ws / STATE_FILE
    if p.is_file():
        try:
            st = json.loads(p.read_text(encoding="utf-8"))
        except Exception:  # noqa: BLE001
            st = {}
    has_sub = main_source_dir(ws)[0] is not None
    return {
        "state": st.get("state") or "未开赛",
        "used_min": 0.0,
        "left_min": LIMIT_MIN,
        "has_submission": has_sub,
        "frozen": st.get("frozen"),
    }


def describe(ws: Path) -> str:
    """一行状态文字（列表里显示）。"""
    return "%s（框架版：计时未接入）" % status(ws)["state"]
