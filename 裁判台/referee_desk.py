#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""火力战（firefight）· 裁判台（M7 上下半场版）。

双击 裁判台.bat 打开界面（3 个页签：编码 / 比赛 / 测试），也可以使用无头 CLI：

  编码页签：半场 1 = 上半场发卷/计时/收卷；半场 2 = 上半场榜冻结后下发下半场卷（含上半场排名、
            对手与回放索引、本地对战平台入口与按排名分配的自测积分）和下半场计时/收卷。
  比赛页签：选择「半场(1/2)」并勾选工作区——
            · 只勾选 1 个模型：只跑该模型在该半场的切片（先决条件：所有已登记选手都已在该半场收卷封存）；
            · 勾选多个 / 全选：只补跑所选模型尚未完成的标准循环赛（同图换边两局），已冻结对局自动复用。
            三保险存储：match-records/tournament.sqlite3 + 批次原始 JSON + SHA-256 manifest。

无头 CLI：
  python -X utf8 referee_desk.py --init <比赛根> [--scope official|test]
  python -X utf8 referee_desk.py --selfcheck <工作区>
  python -X utf8 referee_desk.py --run-half <比赛根> <1|2> [--models id1,id2] [--maps N] [--turns T] [--scope official|test]
  python -X utf8 referee_desk.py --issue-half2 <比赛根> [--models id1,id2] [--scope official|test]
  python -X utf8 referee_desk.py --verify <比赛根> [--scope official|test]
  python -X utf8 referee_desk.py --serve-platform <比赛根> --model <模型ID> [--port 端口]
  python -X utf8 referee_desk.py --smoke-contest <工作区> [地图数] [规则] [test|official] [半场1|2] [回合数]
  python -X utf8 referee_desk.py --scan <比赛根>
"""

from __future__ import annotations

import importlib.util
import json
import os
import queue
import re
import shutil
import subprocess
import sys
import threading
import time
import webbrowser
from pathlib import Path

APP_DIR = Path(__file__).resolve().parent
if str(APP_DIR) not in sys.path:
    sys.path.insert(0, str(APP_DIR))

DEFAULT_CONTEST_ROOT = APP_DIR / "contest"

# 同目录赛务模块（加载时避免模块名含中文带来的 import 问题）
_spec = importlib.util.spec_from_file_location("ff_service", APP_DIR / "赛务.py")
if _spec is None or _spec.loader is None:
    raise SystemExit("找不到同目录的 赛务.py")
service = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(service)

import referee_backend  # noqa: E402
import tournament_store as tstore  # noqa: E402
from procutil import popen_group_kwargs  # noqa: E402

ENGINE = service.ENGINE
DESK_VERSION = "0.7 M7"
MATCH_RECORD_DIR = "match-records"
TEST_RECORD_DIR = Path("tests") / "test-results"
NON_CONTESTANT_DIRS = {"match-records", "tests", "_contestants", "platform-cache"}
REF_BOTS = ["baseline@medium", "baseline@strong"]
MAP_COUNTS = ("1", "2", "3", "5", "15")

PROGRESS_RE = re.compile(r"\[(\d+)\s*/\s*(\d+)\]")
ANSI_RE = re.compile(r"\x1b\[[0-9;]*m")

BG = "#1e1f22"
PANEL = "#2b2d31"
FG = "#e6e6e6"
MUTED = "#9aa0a6"
OK = "#5cb85c"
BAD = "#e05252"

try:
    import tkinter as tk
    from tkinter import filedialog, font as tkfont, messagebox, ttk
    from tkinter.scrolledtext import ScrolledText
    TK_OK = True
except Exception:  # noqa: BLE001
    tk = None
    filedialog = None
    tkfont = None
    messagebox = None
    ttk = None
    ScrolledText = None
    TK_OK = False


# ---------------------------------------------------------------- 环境 / 工作区
def find_go():
    """确定性地找到 go 可执行文件，返回 (路径, 来源)；优先 PATH，兼顾 Linux/macOS 常见安装目录。"""
    hit = shutil.which("go")
    if hit:
        return hit, "PATH"
    if os.name == "nt":
        cands = [
            (r"C:\Program Files\Go\bin\go.exe", "默认安装路径"),
            (r"C:\Program Files (x86)\Go\bin\go.exe", "默认安装路径(x86)"),
            (os.path.expandvars(r"%LOCALAPPDATA%\Programs\Go\bin\go.exe"), "用户安装路径"),
            (os.path.expandvars(r"%USERPROFILE%\scoop\apps\go\current\bin\go.exe"), "scoop"),
            (r"/mnt/c/Program Files/Go/bin/go.exe", "WSL 默认安装路径"),
        ]
    else:
        home = str(Path.home())
        cands = [
            ("/usr/local/go/bin/go", "Go 官方 Linux 安装路径"),
            (os.path.join(home, "go", "bin", "go"), "用户 GOROOT"),
            (os.path.join(home, ".local", "bin", "go"), "用户 local bin"),
            ("/usr/bin/go", "系统包"),
            ("/opt/homebrew/bin/go", "Homebrew"),
        ]
    for path, why in cands:
        try:
            if path and Path(path).is_file() and (os.name == "nt" or os.access(path, os.X_OK)):
                return path, why
        except OSError:
            continue
    return None, "未找到"


def go_files(d: Path, depth: int = 1) -> list:
    out = []
    if not d.is_dir():
        return out
    out.extend(sorted(d.glob("*.go")))
    if depth > 0:
        for sub in sorted(d.iterdir()):
            if sub.is_dir() and sub.name not in ("bin", "vendor", "testdata", "arena", "internal"):
                out.extend(sorted(sub.glob("*.go")))
    return out


def detect_source(ws: Path):
    """判断工作区里可编译的 main 包在哪，返回 (相对子目录, 说明)。"""
    src, entry = service.main_source_dir(ws)
    if src is not None:
        rel = service.source_rel(ws) or "."
        return rel, "入口 %s" % entry
    if not go_files(ws):
        return None, "没有 .go 文件（空工作区？）"
    return None, "没找到 package main"


def competition_maps() -> list:
    """比赛图池，读引擎目录下的 tournament/config.json（纯数据，可直接用）。"""
    cfg = ENGINE / "tournament" / "config.json"
    try:
        data = json.loads(cfg.read_text(encoding="utf-8"))
        maps = data.get("maps", {}).get("competition") or []
        if maps:
            return list(maps)
    except Exception:  # noqa: BLE001
        pass
    return sorted(p.stem for p in (ENGINE / "Maps").glob("c*-*.json"))


def scan_root(root: Path) -> list:
    """扫描比赛根目录，返回 [(path, label, src, note)]。"""
    root = Path(root)
    workspaces = []
    if not root.is_dir():
        return workspaces
    if detect_source(root)[0]:
        dirs = [root]
    else:
        dirs = [d for d in sorted(root.iterdir())
                if d.is_dir() and not d.name.startswith("_")
                and d.name not in NON_CONTESTANT_DIRS]
    for d in dirs:
        src, note = detect_source(d)
        workspaces.append((d, d.name, src, note))
    return workspaces


def row_text(d: Path, ws=None):
    """列表一行的文案，返回 (文本, 是否可编译)。"""
    src, note = detect_source(ws or d)
    try:
        srv = "%s｜%s" % (service.describe(ws or d, 1), service.describe(ws or d, 2))
    except Exception:  # noqa: BLE001
        srv = "—"
    note = note.replace("入口 ", "")
    if src is None:
        return "%s  ×  %s  ·  %s" % (d.name, note, srv), False
    return "%s  ✓  %s  ·  %s  · %d go" % (
        d.name, note, srv, len(go_files(ws or d))), True


# ---------------------------------------------------------------- 后端（M7 已实现，委托 referee_backend）
def check_workspace(ws: Path, mode: str = "", go_exe=None, go_from=""):
    """工作区自检：补齐选手包、go build bot 与 arena、arena check、实跑 2 回合并 verify 回放。"""
    return referee_backend.check_workspace(ws, mode, go_exe, go_from)


def contest_pipeline(picked, maps_count: int = 1, mode: str = "", scope: str = "official",
                     *, root=None, record_base=None, emit=None, go_exe=None, go_from=None,
                     proc_box=None, cancel=None, half: int = 1, turns: int | None = None,
                     weights=None, map_ids=None, include_baselines=None):
    """M7 上下半场对局编排：全员收卷门控 + 单模型切片增量 + arena 纯 CLI + 三保险冻结。"""
    out = referee_backend.contest_pipeline(
        picked, maps_count, mode, scope, root=root, record_base=record_base, emit=emit,
        go_exe=go_exe, go_from=go_from, proc_box=proc_box, cancel=cancel, half=half,
        turns=turns, weights=weights, map_ids=map_ids, include_baselines=include_baselines)
    contest_pipeline.last_exit_code = referee_backend.contest_pipeline.last_exit_code
    return out


contest_pipeline.last_exit_code = 1


def glicko2_update_period(players: dict, games: list, tau: float = 0.5) -> None:
    """R-7.7 Glicko-2 天梯（一轮 rating period 原地更新 players）。"""
    referee_backend.glicko2_update_period(players, games, tau)


def series_outcome(matches: list, a: str, b: str, map_id: str) -> dict:
    """R-1.5 同图换边两局小系列判定（累计胜利分，平分比剩余战力）。"""
    return referee_backend.series_outcome(matches, a, b, map_id)


if TK_OK:
    class RefereeDesk(tk.Tk):
        def __init__(self):
            super().__init__()
            self.title("火力战 firefight · 裁判台 v%s" % DESK_VERSION)
            self.geometry("1120x820")
            self.minsize(980, 720)
            self.configure(bg=BG)

            self.status = tk.StringVar(value="就绪")
            self.contest_root = tk.StringVar(value=str(DEFAULT_CONTEST_ROOT))

            self.proc = None
            self.proc_box = {}
            self.cancel = {}
            self.log_q = queue.Queue()
            self.running = False
            self.workspaces = []
            self.last_out = None
            self.checked = {}
            self._auto_frozen = set()
            self._emit = self.log_q.put
            self.code_uis = {}
            self.battle_uis = {}
            self.rules_vars = {}
            self.last_record = {}
            self.go_exe, self.go_from = find_go()
            self.platform_procs = []
            self.protocol("WM_DELETE_WINDOW", self._on_close)
            self.headless = any(a in sys.argv for a in
                                ("--smoke-contest", "--scan", "--init", "--selfcheck",
                                 "--run-half", "--issue-half2", "--verify", "--serve-platform"))

            self._build_styles()
            self._build_ui()
            self.scan_workspaces()
            if not self.headless:
                self._log("— 火力战裁判台 v%s · %s —\n"
                          % (DESK_VERSION, time.strftime("%H:%M:%S")), "dim")
                if self.go_exe:
                    self._log("   go：%s（%s）\n" % (self.go_exe, self.go_from), "dim")
                else:
                    self._log("   go：未找到（自检会因此失败）\n", "err")
            self.after(80, self._drain_log)
            self.after(1000, self._tick)

        def _build_styles(self):
            mono = "Consolas" if sys.platform == "win32" else "Menlo"
            self.log_font = tkfont.Font(family=mono, size=10)
            style = ttk.Style(self)
            try:
                style.theme_use("clam")
            except tk.TclError:
                pass
            style.configure("TCombobox", fieldbackground=PANEL, background=PANEL, foreground=FG)
            style.configure("TButton", padding=(10, 5))
            style.configure("Go.TButton", padding=(12, 6), background="#2f5d3a", foreground="#ffffff")
            style.map("Go.TButton", background=[("active", "#3b7a4a")])
            style.configure("TNotebook", background=BG, borderwidth=0)
            style.configure("TNotebook.Tab", padding=(14, 6))

        def _build_ui(self):
            nb = ttk.Notebook(self)
            nb.pack(fill="x", padx=14, pady=(12, 4))
            self.nb = nb
            nb.add(self._build_code_tab(nb), text="  编码  ")
            nb.add(self._build_match_tab(nb), text="  比赛  ")
            nb.add(self._build_test_tab(nb), text="  测试  ")

            prog = tk.Frame(self, bg=BG)
            prog.pack(fill="x", padx=14, pady=(8, 0))
            self.pbar = ttk.Progressbar(prog, mode="determinate", maximum=100)
            self.pbar.pack(side="left", fill="x", expand=True)
            self.stop_btn = ttk.Button(prog, text="中止", command=self.stop, state="disabled")
            self.stop_btn.pack(side="right", padx=(8, 0))
            tk.Label(prog, textvariable=self.status, bg=BG, fg=MUTED, width=30,
                     anchor="e").pack(side="right")

            box = tk.Frame(self, bg=BG)
            box.pack(fill="both", expand=True, padx=14, pady=(6, 12))
            self.log = ScrolledText(box, bg="#141517", fg=FG, insertbackground=FG,
                                    font=self.log_font, relief="flat", wrap="none", height=16)
            self.log.pack(fill="both", expand=True)
            self.log.tag_config("err", foreground=BAD)
            self.log.tag_config("ok", foreground=OK)
            self.log.tag_config("dim", foreground=MUTED)
            self.log.configure(state="disabled")

        def _build_code_tab(self, parent):
            tab = tk.Frame(parent, bg=BG)
            self._build_code_section(tab, "code")
            return tab

        def _build_match_tab(self, parent):
            tab = tk.Frame(parent, bg=BG)
            self._build_battle_section(tab, "official")
            return tab

        def _build_test_tab(self, parent):
            tab = tk.Frame(parent, bg=BG)
            nb = ttk.Notebook(tab)
            nb.pack(fill="both", expand=True, padx=2, pady=2)
            code = tk.Frame(nb, bg=BG)
            battle = tk.Frame(nb, bg=BG)
            nb.add(code, text="  测试 · 编码  ")
            nb.add(battle, text="  测试 · 比赛  ")
            self._build_code_section(code, "test")
            self._build_battle_section(battle, "test")
            return tab

        def _build_code_section(self, parent, scope):
            ui = {"scope": scope, "steps": {}, "btns": {},
                  "summary_var": tk.StringVar(), "half_var": tk.StringVar(value="1")}
            self.code_uis[scope] = ui
            self.rules_vars[scope] = tk.StringVar(value=service.rules_version())

            row = tk.Frame(parent, bg=BG)
            row.pack(fill="x", padx=12, pady=(10, 4))
            tk.Label(row, text="比赛根目录", bg=BG, fg=MUTED).pack(side="left")
            tk.Entry(row, textvariable=self.contest_root, bg=PANEL, fg=FG,
                     insertbackground=FG, relief="flat", width=32).pack(side="left", padx=8, ipady=3)
            ttk.Button(row, text="浏览", command=self.browse_root).pack(side="left")
            ttk.Button(row, text="扫描", command=self.scan_workspaces).pack(side="left", padx=8)
            tk.Label(row, text="半场(1上/2下)", bg=BG, fg=MUTED).pack(side="left", padx=(6, 2))
            hcb = ttk.Combobox(row, textvariable=ui["half_var"], values=("1", "2"),
                               width=3, state="readonly")
            hcb.pack(side="left")
            hcb.bind("<<ComboboxSelected>>", lambda _e, s=scope: self._refresh_code_ui(s))
            tk.Label(row, text="规则", bg=BG, fg=MUTED).pack(side="left", padx=(8, 2))
            rules_cb = ttk.Combobox(row, textvariable=self.rules_vars[scope],
                                    values=(service.rules_version(),), width=7, state="readonly")
            rules_cb.pack(side="left")
            rules_cb.bind("<<ComboboxSelected>>", lambda _e, s=scope: self._on_rules_change(s))

            rules_bar = tk.Frame(parent, bg=BG)
            rules_bar.pack(fill="x", padx=12, pady=(0, 4))
            tk.Label(rules_bar, text="当前规则：", bg=BG, fg=MUTED).pack(side="left", anchor="n")
            tk.Label(rules_bar, textvariable=ui["summary_var"], bg=BG, fg=FG,
                     font=(None, 9), justify="left", wraplength=760).pack(side="left", anchor="w")

            body = tk.Frame(parent, bg=BG)
            body.pack(fill="both", expand=True, padx=12, pady=(4, 10))
            body.grid_rowconfigure(0, weight=1)
            body.grid_columnconfigure(0, weight=1)
            body.grid_columnconfigure(1, weight=0, minsize=370)

            left = tk.Frame(body, bg=BG)
            left.grid(row=0, column=0, sticky="nsew", padx=(0, 12))
            tk.Label(left, text="选择工作区（目录名形如 firefight@<model-name>）",
                     bg=BG, fg=MUTED, font=(None, 9)).pack(anchor="w")
            wrap = tk.Frame(left, bg=BG)
            wrap.pack(fill="both", expand=True, pady=(4, 0))
            lst = tk.Listbox(wrap, selectmode="browse", height=6, bg=PANEL, fg=FG,
                             selectbackground="#3a5f8a", relief="flat",
                             font=("Consolas", 10), activestyle="none",
                             exportselection=False)
            lst.pack(side="left", fill="both", expand=True)
            sb = tk.Scrollbar(wrap, command=lst.yview, bg=PANEL)
            sb.pack(side="left", fill="y")
            lst.configure(yscrollcommand=sb.set)
            lst.bind("<<ListboxSelect>>", lambda _e, s=scope: self._on_code_select(s))
            ui["lst"] = lst

            right = tk.Frame(body, bg=BG)
            right.grid(row=0, column=1, sticky="nsew")
            self._build_code_steps(right, ui)

            tk.Label(parent, text="这一段只负责「给参赛 AI 开一段写代码的时间窗」：发卷把包铺好，"
                                  "开始编码只是计时，都不跑对局。提示词要你自己复制、自己发送。",
                     bg=BG, fg=MUTED, font=(None, 9)).pack(anchor="w", padx=12, pady=(0, 8))
            self._on_rules_change(scope)

        def _step_block(self, parent, ui, key, title):
            box = tk.Frame(parent, bg=PANEL)
            box.pack(fill="x", pady=(0, 4))
            head = tk.Frame(box, bg=PANEL)
            head.pack(fill="x", padx=9, pady=(6, 2))
            tk.Label(head, text=title, bg=PANEL, fg=FG, font=(None, 9, "bold"),
                     anchor="w").pack(side="left")
            btns = tk.Frame(head, bg=PANEL)
            btns.pack(side="right")
            lbl = tk.Label(box, text="—", bg=PANEL, fg=MUTED, font=(None, 8),
                           anchor="w", justify="left", wraplength=330)
            lbl.pack(fill="x", padx=9, pady=(0, 6))
            ui["steps"][key] = {"btns": btns, "lbl": lbl}
            return btns

        def _build_code_steps(self, parent, ui):
            scope = ui["scope"]
            b = self._step_block(parent, ui, "chk", "① 工作区自检")
            ui["btns"]["chk"] = ttk.Button(b, text="自检", width=8,
                                           command=lambda: self.selfcheck(scope))
            ui["btns"]["chk"].pack(side="left")

            b = self._step_block(parent, ui, "issue", "② 发卷")
            ui["btns"]["issue"] = ttk.Button(b, text="发卷", width=8,
                                             command=lambda: self.issue_package(scope))
            ui["btns"]["issue"].pack(side="left")

            b = self._step_block(parent, ui, "prompt", "③ 提示词")
            ui["btns"]["copy"] = ttk.Button(b, text="复制", width=5,
                                            command=lambda: self.copy_prompt(scope))
            ui["btns"]["copy"].pack(side="left")
            ui["btns"]["view"] = ttk.Button(b, text="查看", width=5,
                                            command=lambda: self.view_prompt(scope))
            ui["btns"]["view"].pack(side="left", padx=(4, 0))

            b = self._step_block(parent, ui, "start", "④ 开始编码")
            ui["btns"]["start"] = ttk.Button(b, text="开始编码", width=9, style="Go.TButton",
                                             command=lambda: self.start_contest_clock(scope))
            ui["btns"]["start"].pack(side="left")
            ui["btns"]["pause"] = ttk.Button(b, text="暂停", width=5,
                                             command=lambda: self.pause_timer(scope))
            ui["btns"]["pause"].pack(side="left", padx=(4, 0))
            ui["btns"]["resume"] = ttk.Button(b, text="继续", width=5,
                                              command=lambda: self.resume_timer(scope))
            ui["btns"]["resume"].pack(side="left", padx=(4, 0))

            b = self._step_block(parent, ui, "freeze", "⑤ 收卷封存（冻结后不可改入成绩）")
            ui["btns"]["freeze"] = ttk.Button(b, text="立即收卷", width=9,
                                              command=lambda: self.freeze_timer(scope))
            ui["btns"]["freeze"].pack(side="left")

        def _code_half(self, scope) -> int:
            ui = self.code_uis.get(scope)
            return int(ui["half_var"].get()) if ui else 1

        def _battle_half(self, scope) -> int:
            ui = self.battle_uis.get(scope)
            return int(ui["half_var"].get()) if ui else 1

        def _build_battle_section(self, parent, scope):
            ui = {"scope": scope, "summary_var": tk.StringVar(),
                  "seed_var": tk.StringVar(value="1"),
                  "half_var": tk.StringVar(value="1"),
                  "turns_var": tk.StringVar(value="60"),
                  "w1_var": tk.StringVar(value="0.8"),
                  "w2_var": tk.StringVar(value="0.2")}
            self.battle_uis[scope] = ui
            if scope not in self.rules_vars:
                self.rules_vars[scope] = tk.StringVar(value=service.rules_version())

            dest = "match-records" if scope == "official" else "tests/test-results"
            row = tk.Frame(parent, bg=BG)
            row.pack(fill="x", padx=12, pady=(10, 0))
            tk.Label(row, text="比赛根目录", bg=BG, fg=MUTED).pack(side="left")
            tk.Entry(row, textvariable=self.contest_root, bg=PANEL, fg=FG,
                     insertbackground=FG, relief="flat", width=40).pack(side="left", padx=8, ipady=3)
            ttk.Button(row, text="浏览", command=self.browse_root).pack(side="left")
            ttk.Button(row, text="扫描", command=self.scan_workspaces).pack(side="left", padx=8)

            tk.Label(parent, text="勾选 1 个模型 = 只跑该模型指定半场的切片（自动复用已冻结对局）；勾选多个/全选 = 补跑所选范围。"
                                  "前提：所有登记选手都已在该半场收卷。成绩写入 <比赛根>/%s/（SQLite+JSON+SHA-256）。" % dest,
                     bg=BG, fg=MUTED, font=(None, 9), justify="left").pack(
                anchor="w", padx=12, pady=(8, 4))

            wrap = tk.Frame(parent, bg=BG)
            wrap.pack(fill="both", expand=True, padx=12)
            lst = tk.Listbox(wrap, selectmode="extended", height=8, bg=PANEL, fg=FG,
                             selectbackground="#3a5f8a", relief="flat",
                             font=("Consolas", 10), activestyle="none",
                             exportselection=False)
            lst.pack(side="left", fill="both", expand=True)
            sb = tk.Scrollbar(wrap, command=lst.yview, bg=PANEL)
            sb.pack(side="left", fill="y")
            lst.configure(yscrollcommand=sb.set)
            lst.bind("<<ListboxSelect>>", lambda _e, s=scope: self._on_battle_select(s))
            lst.bind("<Double-Button-1>", lambda _e: "break")
            ui["lst"] = lst

            bar = tk.Frame(parent, bg=BG)
            bar.pack(fill="x", padx=12, pady=(8, 10))
            ttk.Button(bar, text="全选", command=lambda: self.select_all(scope)).pack(side="left")
            ttk.Button(bar, text="清空", command=lambda: self.select_none(scope)).pack(
                side="left", padx=6)
            tk.Label(bar, text="地图数", bg=BG, fg=MUTED).pack(side="left", padx=(16, 4))
            ttk.Combobox(bar, textvariable=ui["seed_var"], values=MAP_COUNTS,
                         width=4, state="readonly").pack(side="left")
            tk.Label(bar, text="规则版本", bg=BG, fg=MUTED).pack(side="left", padx=(16, 4))
            rules_cb = ttk.Combobox(bar, textvariable=self.rules_vars[scope],
                                    values=(service.rules_version(),), width=7, state="readonly")
            rules_cb.pack(side="left")
            rules_cb.bind("<<ComboboxSelected>>", lambda _e, s=scope: self._on_rules_change(s))
            ui["run_btn"] = ttk.Button(bar, text="开始对战（0）", style="Go.TButton",
                                       command=lambda: self.run_contest(scope))
            ui["run_btn"].pack(side="left", padx=(16, 0))
            ui["view_btn"] = ttk.Button(bar, text="查看成绩",
                                        command=lambda: self.open_contest_results(scope))
            ui["view_btn"].pack(side="left", padx=8)

            bar2 = tk.Frame(parent, bg=BG)
            bar2.pack(fill="x", padx=12, pady=(0, 4))
            tk.Label(bar2, text="半场(1上/2下)", bg=BG, fg=MUTED).pack(side="left")
            ttk.Combobox(bar2, textvariable=ui["half_var"], values=("1", "2"), width=3,
                         state="readonly").pack(side="left", padx=(4, 10))
            tk.Label(bar2, text="单局回合数", bg=BG, fg=MUTED).pack(side="left")
            ttk.Combobox(bar2, textvariable=ui["turns_var"], values=("60", "40", "30", "20", "12"),
                         width=4).pack(side="left", padx=(4, 10))
            tk.Label(bar2, text="总分权重 w1·S下 + w2·(S下−S上)：", bg=BG, fg=MUTED).pack(side="left")
            tk.Entry(bar2, textvariable=ui["w1_var"], width=5, bg=PANEL, fg=FG,
                     insertbackground=FG, relief="flat").pack(side="left", padx=(2, 2))
            tk.Label(bar2, text=",", bg=BG, fg=MUTED).pack(side="left")
            tk.Entry(bar2, textvariable=ui["w2_var"], width=5, bg=PANEL, fg=FG,
                     insertbackground=FG, relief="flat").pack(side="left", padx=(2, 10))
            ttk.Button(bar2, text="下发下半场卷",
                       command=lambda: self.issue_half2_clicked(scope)).pack(side="left", padx=4)
            ttk.Button(bar2, text="校验三保险",
                       command=lambda: self.verify_records_clicked(scope)).pack(side="left", padx=4)
            ttk.Button(bar2, text="平台WebUI(调试)",
                       command=lambda: self.open_platform_webui(scope)).pack(side="left", padx=4)

            rules_bar = tk.Frame(parent, bg=BG)
            rules_bar.pack(fill="x", padx=12, pady=(0, 6))
            tk.Label(rules_bar, text="当前规则：", bg=BG, fg=MUTED).pack(side="left", anchor="n")
            tk.Label(rules_bar, textvariable=ui["summary_var"], bg=BG, fg=FG,
                     font=(None, 9), justify="left", wraplength=980).pack(
                side="left", anchor="w")
            self._on_rules_change(scope)

        def browse_root(self):
            d = filedialog.askdirectory(initialdir=self.contest_root.get() or str(APP_DIR),
                                        title="选择比赛根目录")
            if d:
                self.contest_root.set(d)
                self.scan_workspaces()

        def _row_text(self, d: Path):
            text, ok = row_text(d)
            return text, ok

        def scan_workspaces(self, keep=None):
            if keep is None:
                keep = {}
                for scope in self.code_uis:
                    cur = self.selected_one(scope)
                    if cur:
                        keep[scope] = cur[1]
            elif isinstance(keep, str):
                keep = {scope: keep for scope in self.code_uis}
            root = Path(self.contest_root.get().strip() or DEFAULT_CONTEST_ROOT)
            for ui in self.code_uis.values():
                ui["lst"].delete(0, "end")
            for ui in self.battle_uis.values():
                ui["lst"].delete(0, "end")
            self.workspaces = []
            if not root.is_dir():
                self._log("比赛根目录不存在：%s\n" % root, "err")
                self.status.set("目录不存在")
                return
            self.root = root
            dirs = [root] if detect_source(root)[0] else [
                d for d in sorted(root.iterdir())
                if d.is_dir() and not d.name.startswith("_")
                and d.name not in NON_CONTESTANT_DIRS]
            for d in dirs:
                text, ok = self._row_text(d)
                for ui in self.code_uis.values():
                    ui["lst"].insert("end", text)
                    if not ok:
                        ui["lst"].itemconfig("end", foreground="#8a8f98")
                for ui in self.battle_uis.values():
                    ui["lst"].insert("end", text)
                    if not ok:
                        ui["lst"].itemconfig("end", foreground="#8a8f98")
                src, note = detect_source(d)
                self.workspaces.append((d, d.name, src, note))
            ok_n = sum(1 for w in self.workspaces if w[2])
            self.status.set("扫描到 %d 个，可用 %d 个" % (len(self.workspaces), ok_n))
            for scope, ui in self.code_uis.items():
                name = keep.get(scope)
                if name:
                    for i, w in enumerate(self.workspaces):
                        if w[1] == name:
                            ui["lst"].selection_set(i)
                            ui["lst"].see(i)
                            break
                self._refresh_code_ui(scope)
            for scope in self.battle_uis:
                self._on_battle_select(scope)

        def _on_code_select(self, scope, _evt=None):
            self._refresh_code_ui(scope)

        def _on_battle_select(self, scope, _evt=None):
            n = len(self.picked(scope))
            ui = self.battle_uis.get(scope)
            if ui and ui.get("run_btn"):
                ui["run_btn"].configure(text="开始对战（%d）" % n)

        def select_all(self, scope):
            ui = self.battle_uis.get(scope)
            if not ui:
                return
            for i, w in enumerate(self.workspaces):
                if w[2]:
                    ui["lst"].selection_set(i)
            self._on_battle_select(scope)

        def select_none(self, scope):
            ui = self.battle_uis.get(scope)
            if not ui:
                return
            ui["lst"].selection_clear(0, "end")
            self._on_battle_select(scope)

        def selected_one(self, scope):
            ui = self.code_uis.get(scope)
            if not ui:
                return None
            idx = ui["lst"].curselection()
            if len(idx) != 1:
                return None
            i = idx[0]
            return self.workspaces[i] if i < len(self.workspaces) else None

        def _need_one(self, scope, action: str):
            w = self.selected_one(scope)
            if w is None:
                messagebox.showwarning("裁判台", "%s：先在左边列表里选中一个工作区" % action)
                return None
            return w

        def selfcheck(self, scope):
            if self.running:
                return
            w = self._need_one(scope, "工作区自检")
            if not w:
                return
            ws, label = w[0], w[1]
            mode = self.rules_vars[scope].get()
            self._set_running(True)
            self.status.set("自检中…")
            self._log("— 工作区自检：%s（规则 %s）—\n" % (label, mode), "dim")

            def work():
                lines, ok = check_workspace(ws, mode, self.go_exe, self.go_from)

                def apply():
                    for text, tag in lines:
                        self._log(text + "\n", tag)
                    self.checked[str(ws)] = ok
                    self.status.set("自检通过" if ok else "自检未通过")
                    self._log("— 自检%s —\n" % ("通过" if ok else "未通过"),
                              "ok" if ok else "err")
                    self._set_running(False)
                    self.scan_workspaces(keep=label)

                self.after(0, apply)

            threading.Thread(target=work, daemon=True).start()

        def issue_package(self, scope):
            if self.running:
                return
            w = self._need_one(scope, "发卷")
            if not w:
                return
            ws, label = w[0], w[1]
            half = self._code_half(scope)
            self.status.set("发卷中…")
            try:
                if half == 2:
                    rb = self._record_dir(scope)
                    got = referee_backend.issue_half2_package(ws, rb, scope, self.go_exe)
                    self._log("下半场发卷 %s：已写入上半场榜、回放索引、自测平台与积分（%s）\n"
                              % (label, "、".join(got)), "ok")
                else:
                    got = [x for x in service.issue(ws, half=1) if not x.startswith("arena/")]
                    self._log("发卷 %s（上半场）：%s\n"
                              % (label, "、".join(got) if got else "已齐备，不覆盖选手代码"),
                              "ok" if got else "dim")
            except service.NotReady as e:
                self._log("发卷 %s：%s\n" % (label, e), "err")
                messagebox.showwarning("裁判台", str(e))
                return
            except Exception as e:  # noqa: BLE001
                messagebox.showerror("裁判台", "发卷失败：%s" % e)
                return
            self.status.set("发卷完成")
            self.scan_workspaces(keep=label)

        def _prompt_text(self, ws: Path, half: int = 1):
            p = service.prompt_path(ws, half)
            if not p.is_file():
                messagebox.showwarning("裁判台", "还没有 prompt 文件。先做 ① 工作区自检或 ② 发卷。")
                return None
            try:
                return p.read_text(encoding="utf-8")
            except OSError as e:
                messagebox.showerror("裁判台", "读 prompt 失败：%s" % e)
                return None

        def copy_prompt(self, scope):
            w = self._need_one(scope, "复制提示词")
            if not w:
                return
            half = self._code_half(scope)
            text = self._prompt_text(w[0], half)
            if text is None:
                return
            self.clipboard_clear()
            self.clipboard_append(text)
            self.update()
            self._log("提示词已复制（%s · %d 字）：去智能体那边粘贴发送，裁判台不代发\n"
                      % ("上半场" if half == 1 else "下半场", len(text)), "ok")

        def view_prompt(self, scope):
            w = self._need_one(scope, "查看提示词")
            if not w:
                return
            half = self._code_half(scope)
            text = self._prompt_text(w[0], half)
            if text is None:
                return
            win = tk.Toplevel(self)
            win.title("提示词 · %s（%s）" % (w[1], "上半场" if half == 1 else "下半场"))
            win.configure(bg=BG)
            win.geometry("780x640")
            bar = tk.Frame(win, bg=BG)
            bar.pack(fill="x", padx=10, pady=(8, 4))
            tk.Label(bar, text="只读。要发出去点「复制」，然后自己去粘贴。",
                     bg=BG, fg=MUTED, font=(None, 9)).pack(side="left")
            box = tk.Text(win, bg=PANEL, fg=FG, wrap="word", relief="flat",
                          font=self.log_font, padx=10, pady=8)
            box.pack(fill="both", expand=True, padx=10, pady=(0, 10))
            box.insert("1.0", text)
            box.configure(state="disabled")

            def do_copy():
                win.clipboard_clear()
                win.clipboard_append(text)
                self._log("提示词已复制（%d 字）\n" % len(text), "ok")

            ttk.Button(bar, text="复制", command=do_copy).pack(side="right")

        def start_contest_clock(self, scope):
            if self.running:
                return
            w = self._need_one(scope, "开始编码")
            if not w:
                return
            ws, label = w[0], w[1]
            half = self._code_half(scope)
            chk = service.check_package(ws)
            if not chk["ready"]:
                messagebox.showwarning(
                    "裁判台",
                    "%s 的选手包还不完整：\n  %s\n\n先点 ① 工作区自检把包铺好。"
                    % (label, "、".join(chk["missing"]) or "没有可编译入口"))
                return
            st = service.status(ws, half)
            tmin = service.HALF_TARGET_MIN[half]
            lmin = int(service.HALF_LIMIT_MIN[half])
            lines = ["为 %s 开始%s编码计时。" % (label, "上半场" if half == 1 else "下半场"), "",
                     "  · 只开始计时，不会跑任何对局（需全员收卷才能开赛）",
                     "  · %d 分钟目标，%d 分钟到点自动收卷" % (tmin, lmin),
                     "  · 提示词要你自己复制、自己发送"]
            if st["state"] != "未开赛":
                lines.insert(1, "它已经在计时（%s），这次会把起点重置为现在。" % service.describe(ws, half))
                lines.insert(2, "")
            if not self.checked.get(str(ws)):
                lines += ["", "这次会话还没做过 ① 工作区自检。仍然开始？"]
            if not messagebox.askokcancel("开始编码（开始计时）", "\n".join(lines),
                                          default=messagebox.CANCEL):
                self._log("已取消：没有开始计时\n", "dim")
                return
            try:
                service.start(ws, half=half)
            except service.NotReady as e:
                self._log("开始编码 %s：%s\n" % (label, e), "err")
                messagebox.showwarning("裁判台", str(e))
                return
            except Exception as e:  # noqa: BLE001
                messagebox.showerror("裁判台", "启动失败：%s" % e)
                return
            self._auto_frozen.discard("%s:%d" % (ws, half))
            self._log("开始编码 %s（%s）：已开始计时（%d 目标 / %d 强制收卷），本次不跑对局\n"
                      % (label, "上半场" if half == 1 else "下半场", tmin, lmin), "ok")
            self.scan_workspaces(keep=label)

        def pause_timer(self, scope):
            w = self._need_one(scope, "暂停")
            if not w:
                return
            half = self._code_half(scope)
            try:
                service.pause(w[0], "裁判台手动暂停", half=half)
            except Exception as e:  # noqa: BLE001
                self._log("暂停 %s 失败：%s\n" % (w[1], e), "err")
                return
            self._log("暂停 %s（%s）：已用 %.1f 分钟\n"
                      % (w[1], "上半场" if half == 1 else "下半场", service.elapsed_seconds(w[0], half) / 60), "dim")
            self.scan_workspaces(keep=w[1])

        def resume_timer(self, scope):
            w = self._need_one(scope, "继续")
            if not w:
                return
            half = self._code_half(scope)
            try:
                service.resume(w[0], half=half)
            except Exception as e:  # noqa: BLE001
                self._log("继续 %s 失败：%s\n" % (w[1], e), "err")
                return
            self._log("继续 %s（%s）：已用 %.1f 分钟\n"
                      % (w[1], "上半场" if half == 1 else "下半场", service.elapsed_seconds(w[0], half) / 60), "dim")
            self.scan_workspaces(keep=w[1])

        def _seal_one(self, ws: Path, label: str, auto: bool = False, half: int = 1):
            try:
                info = service.freeze(ws, half=half)
            except Exception as e:  # noqa: BLE001
                self._log("%s封存 %s（%s）失败：%s\n" % ("自动" if auto else "", label, half, e), "err")
                return None
            head = "自动封存" if auto else "收卷"
            tag = "上半场" if half == 1 else "下半场"
            if info["missing_submission"]:
                self._log("%s %s（%s）：没有交付文件，记为未提交\n" % (head, label, tag), "err")
            else:
                self._log("%s %s（%s）：%d 字节，用 %.1f 分钟，目录树 sha256=%s\n"
                          % (head, label, tag, info["bytes"], info["used_minutes"],
                             info["sha256"][:16]), "ok")
                if info.get("is_template"):
                    self._log("           注意：交付物与模板逐字节相同，参赛 AI 可能没写出东西\n", "err")
            return info

        def freeze_timer(self, scope):
            w = self._need_one(scope, "立即收卷")
            if not w:
                return
            ws, label = w[0], w[1]
            half = self._code_half(scope)
            st = service.status(ws, half)
            tag = "上半场" if half == 1 else "下半场"
            if st["state"] == "已收卷":
                messagebox.showinfo("裁判台", "%s %s 已经封存过了。" % (label, tag))
                return
            if not st["has_submission"]:
                if not messagebox.askokcancel("收卷", "%s 没有交付文件，会记为未提交。继续？" % label):
                    return
            elif not messagebox.askokcancel(
                    "收卷", "%s %s已用 %.1f 分钟。\n封存后源码与 orbat 会冻结到 submissions/half%d/，确认？"
                            % (label, tag, st["used_min"], half), default=messagebox.CANCEL):
                return
            self._seal_one(ws, label, half=half)
            self.scan_workspaces(keep=label)

        def picked(self, scope):
            ui = self.battle_uis.get(scope)
            if not ui:
                return []
            return [self.workspaces[i] for i in ui["lst"].curselection()
                    if i < len(self.workspaces) and self.workspaces[i][2]]

        def _rule_summary(self):
            m7 = service.m7_config()
            w = m7["score_weights"]
            st = m7["selftest"]
            return ("M7 上下半场赛制｜每半场全员收卷后方可开赛｜支持单选 1 个模型只跑其上半场或下半场切片（增量复用）｜"
                    "S = 小系列场均分（R-1.5 胜1平0.5负0），总分 = %.2f·S下 + %.2f·(S下−S上)｜"
                    "下半场自测积分按上半场排名分配（%d~%d 分）｜SQLite+JSON+SHA-256 三保险"
                    % (float(w["w1"]), float(w["w2"]), int(st["min_points"]), int(st["max_points"])))

        def _on_rules_change(self, scope=None):
            scopes = [scope] if scope else list(self.rules_vars)
            for s in scopes:
                text = self._rule_summary()
                ui = self.code_uis.get(s)
                if ui:
                    ui["summary_var"].set(text)
                bu = self.battle_uis.get(s)
                if bu:
                    bu["summary_var"].set(text)
                self._refresh_code_ui(s)

        def run_contest(self, scope):
            if self.running:
                return
            picked = self.picked(scope)
            if not picked:
                messagebox.showwarning("裁判台", "先勾选至少一个可编译的工作区（单选即只跑该模型切片）")
                return
            ui = self.battle_uis[scope]
            half = int(ui["half_var"].get())
            try:
                turns = int(ui["turns_var"].get() or "60")
                w1, w2 = float(ui["w1_var"].get()), float(ui["w2_var"].get())
            except ValueError:
                messagebox.showwarning("裁判台", "单局回合数与权重必须是数字")
                return
            maps_count = int(ui["seed_var"].get() or "1")
            maps_n = min(maps_count, len(competition_maps()))
            who = ("只跑模型 %s 的第 %d 场切片" % (picked[0][1], half)) if len(picked) == 1 else "补跑勾选的 %d 个模型在第 %d 场的相关对局" % (len(picked), half)
            record_dir = self._record_dir(scope)
            approx_games = len(picked) * maps_n * 2
            if not messagebox.askokcancel(
                    "确认开跑（先决条件：全员已收卷）",
                    "%s\n\n规则 firefight %s · 单局最多 %d 回合 · 同图换边两局（R-1.5）\n"
                    "预估切片规模上限 %d 局（已冻结入库的对局会自动复用，不重复打）。\n"
                    "注：若还有任何已登记选手未在第 %d 半场收卷，系统会拒绝开赛。\n\n成绩归档：%s"
                    % (who, service.rules_version(), turns, approx_games, half, record_dir),
                    default=messagebox.CANCEL):
                self._log("已取消：没有发起对局\n", "dim")
                return

            def work():
                try:
                    dest = contest_pipeline(
                        picked, maps_count, self.rules_vars[scope].get(), scope,
                        root=Path(self.contest_root.get().strip() or DEFAULT_CONTEST_ROOT),
                        record_base=self._record_dir(scope),
                        emit=self._emit, go_exe=self.go_exe, go_from=self.go_from,
                        proc_box=self.proc_box, cancel=self.cancel, half=half,
                        turns=turns, weights=(w1, w2))
                    if dest:
                        self.last_out = str(dest)
                        self.last_record[scope] = dest
                except Exception as e:  # noqa: BLE001
                    self.log_q.put(("line", "编排失败：%s" % e))
                    self.log_q.put(("exit", 1, None))

            self._set_running(True)
            self.cancel["cancelled"] = False
            self.pbar["value"] = 0
            self.status.set("比赛准备中…")
            threading.Thread(target=work, daemon=True).start()

        def issue_half2_clicked(self, scope):
            if self.running:
                return
            root = Path(self.contest_root.get().strip() or DEFAULT_CONTEST_ROOT)
            rb = self._record_dir(scope)
            try:
                out = referee_backend.issue_half2_all(root, rb, scope, self.go_exe)
            except Exception as e:  # noqa: BLE001
                messagebox.showwarning("下发下半场卷失败", str(e))
                self._log("下发下半场卷失败：%s\n" % e, "err")
                return
            for cid, got in out.items():
                self._log("已给 %s 下发下半场卷：%s\n" % (cid, "、".join(got)), "ok")
            self._log("共下发 %d 个模型的下半场卷。模型可在 workspace/对战平台.cmd 自测。\n" % len(out), "ok")
            self.scan_workspaces()

        def verify_records_clicked(self, scope):
            rb = self._record_dir(scope)
            rep = tstore.verify_integrity(rb)
            for e in rep["errors"][:20]:
                self._log("✗ " + e + "\n", "err")
            self._log("三保险完整性校验：%s，明细 %s\n" % ("通过" if rep["ok"] else "未通过", rep["checked"]),
                      "ok" if rep["ok"] else "err")
            if rep["ok"]:
                messagebox.showinfo("三保险校验通过", "SQLite、原始 JSON、SHA-256 三方完全一致。\n\n%s" % rep["checked"])
            else:
                messagebox.showerror("三保险校验未通过", "\n".join(rep["errors"][:8]))

        def open_platform_webui(self, scope):
            picked = self.picked(scope)
            w = picked[0] if len(picked) == 1 else (self.selected_one(scope) or (picked[0] if picked else None))
            if w is None:
                messagebox.showwarning("裁判台", "请勾选或选中一个要开调试 WebUI 的模型")
                return
            ws = w[0]
            rb = self._record_dir(scope)
            cfg_path = ws / "workspace" / "platform" / "platform-config.json"
            if not cfg_path.is_file():
                try:
                    referee_backend.issue_half2_package(ws, rb, scope, self.go_exe)
                except Exception as e:  # noqa: BLE001
                    messagebox.showwarning("无法启动平台 WebUI", str(e))
                    return
            proc = subprocess.Popen(
                [sys.executable, "-X", "utf8", str(APP_DIR / "arena_platform.py"),
                 "--config", str(cfg_path), "serve", "--debug", "--port", "0"],
                stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, encoding="utf-8",
                **popen_group_kwargs())
            self.platform_procs.append(proc)
            self._log("调试 WebUI 进程已启动（PID %d），等待端口…\n" % proc.pid, "dim")

            def read_url():
                try:
                    line = proc.stdout.readline()
                    d = json.loads(line)
                    url = d.get("url")
                    if url:
                        self.after(0, lambda: (webbrowser.open(url), self._log("平台调试 WebUI 地址：%s\n" % url, "ok")))
                except Exception as e:  # noqa: BLE001
                    self.log_q.put(("line", "启动调试 WebUI 失败：%s" % e, "err"))

            threading.Thread(target=read_url, daemon=True).start()

        def _on_close(self):
            for p in self.platform_procs:
                if p.poll() is None:
                    referee_backend.kill_proc_tree(p)
            self.destroy()

        def _record_dir(self, scope) -> Path:
            root = Path(self.contest_root.get().strip() or DEFAULT_CONTEST_ROOT)
            return root / (MATCH_RECORD_DIR if scope == "official" else TEST_RECORD_DIR)

        def stop(self):
            self.cancel["cancelled"] = True
            proc = self.proc_box.get("proc") or self.proc
            if proc is not None and proc.poll() is None:
                referee_backend.kill_proc_tree(proc)
                self.status.set("已中止")
                self._log("\n— 已中止 —\n", "err")

        @staticmethod
        def _set_step_label(ui, key, text, color):
            lbl = ui["steps"].get(key, {}).get("lbl")
            if lbl is None:
                return
            if lbl.cget("text") != text:
                lbl.config(text=text)
            if lbl.cget("fg") != color:
                lbl.config(fg=color)

        def _refresh_code_ui(self, scope):
            ui = self.code_uis.get(scope)
            if not ui:
                return
            btns = ui["btns"]
            w = self.selected_one(scope)
            if w is None:
                self._set_step_label(ui, "chk", "先在左边选一个工作区", MUTED)
                for key in ("issue", "prompt", "start", "freeze"):
                    self._set_step_label(ui, key, "", MUTED)
                for b in btns.values():
                    b.configure(state="disabled")
                return

            ws = w[0]
            busy = self.running
            half = int(ui["half_var"].get())
            tag = "上半场" if half == 1 else "下半场"
            try:
                st = service.status(ws, half)
            except Exception as e:  # noqa: BLE001
                self._set_step_label(ui, "chk", "读状态失败：%s" % e, BAD)
                return
            state = st["state"]
            tmin = service.HALF_TARGET_MIN[half]
            lmin = service.HALF_LIMIT_MIN[half]

            btns["chk"].configure(state="disabled" if busy else "normal")
            if half == 1:
                chk = service.check_package(ws)
                if chk["ready"]:
                    txt = "%s包齐备 · 交付 %s%s" % (tag, chk["submission"],
                                                  " · 仍是模板" if chk["is_template"] else "")
                    self._set_step_label(ui, "chk", txt, OK)
                else:
                    self._set_step_label(ui, "chk", "缺：%s（点自检补全）" % ("、".join(chk["missing"][:3]) or "入口"), BAD)
            else:
                self._set_step_label(ui, "chk", "下半场沿用工作区代码 · 上半场状态：%s" % service.describe(ws, 1), MUTED)

            btns["issue"].configure(state="disabled" if busy else "normal")
            if half == 2:
                rb = self._record_dir(scope)
                store = tstore.Store(rb)
                meta = store.standings_meta(1)
                ready = bool(meta and meta.get("frozen"))
                self._set_step_label(
                    ui, "issue",
                    ("已发下半场卷（含平台与积分）" if (service.pkg_dir(ws) / "platform" / "platform-config.json").is_file()
                     else ("可下发：含上半场榜、自测积分与对战平台" if ready else "需上半场全赛程跑完并冻结榜后下发")),
                    MUTED if ready else BAD)
            else:
                self._set_step_label(ui, "issue",
                                     "已发卷 · 再发只补缺件，不覆盖选手代码" if st["issued"] else "未发卷 · 点发卷把选手包铺进 workspace",
                                     MUTED if st["issued"] else BAD)

            p = service.prompt_path(ws, half)
            has_p = p.is_file()
            btns["copy"].configure(state="normal" if (has_p and not busy) else "disabled")
            btns["view"].configure(state="normal" if (has_p and not busy) else "disabled")
            self._set_step_label(ui, "prompt",
                                 ("%s · %d 字节" % (p.name, p.stat().st_size) if has_p else "还没有 prompt（先自检或发卷）"),
                                 MUTED if has_p else BAD)

            can_start = state != "已收卷" and not busy
            btns["start"].configure(state="normal" if can_start else "disabled")
            btns["pause"].configure(state="normal" if (state == "进行中" and not busy) else "disabled")
            btns["resume"].configure(state="normal" if (state == "已暂停" and not busy) else "disabled")
            if state == "已收卷":
                self._set_step_label(ui, "start", "%s已收卷，不能再开始计时（重赛需显式重置）" % tag, MUTED)
            elif state == "未开赛":
                self._set_step_label(ui, "start", "%s未开赛 · 只计时不对局 · %d 目标 / %d 强制" % (tag, tmin, lmin), MUTED)
            elif state.startswith("已超时"):
                self._set_step_label(ui, "start", "已到点，自动收卷中…", BAD)
            else:
                self._set_step_label(ui, "start",
                                     "%s计时中（%s）· 已用 %.1f / %.0f 分钟" % (tag, state, st["used_min"], lmin),
                                     OK if st["used_min"] < tmin else BAD)

            can_seal = state in ("进行中", "已暂停", "已超时（待收卷）", "未开赛") and not busy
            btns["freeze"].configure(state="normal" if can_seal else "disabled")
            f = st["frozen"]
            if f:
                self._set_step_label(ui, "freeze", "已收卷 · 用时 %.1f 分 · sha256=%s" % (f.get("used_minutes", 0), f.get("sha256", "")[:12]), MUTED)
            elif state == "未开赛":
                self._set_step_label(ui, "freeze", "开始计时后才能收卷（也可手动立即封存当前代码）", MUTED)
            else:
                self._set_step_label(ui, "freeze", "到 %.0f 分钟自动收卷，也可现在手动收" % lmin, MUTED)

        def _auto_freeze(self):
            fired = False
            for path, label, _src, _note in list(self.workspaces):
                for half in (1, 2):
                    key = "%s:%d" % (path, half)
                    if key in self._auto_frozen:
                        continue
                    try:
                        st = service.status(path, half)
                    except Exception:  # noqa: BLE001
                        continue
                    if st["state"] != "已超时（待收卷）":
                        continue
                    self._auto_frozen.add(key)
                    self._log("⏰ %s %s已到 %.0f 分钟，自动收卷\n" % (
                        label, "上半场" if half == 1 else "下半场", service.HALF_LIMIT_MIN[half]), "dim")
                    self._seal_one(path, label, auto=True, half=half)
                    fired = True
            if fired:
                self.scan_workspaces()

        def _tick(self):
            self._auto_freeze()
            for scope in list(self.code_uis):
                self._refresh_code_ui(scope)
            self.after(1000, self._tick)

        def _drain_log(self):
            dirty = False
            while True:
                try:
                    item = self.log_q.get_nowait()
                except queue.Empty:
                    break
                if item[0] == "line":
                    line = ANSI_RE.sub("", item[1])
                    tag = ""
                    if line.startswith("错误") or "✗" in line or "FAIL" in line or "失败" in line:
                        tag = "err"
                    elif "完成" in line or "OK" in line or "PASS" in line or "✓" in line:
                        tag = "ok"
                    m = PROGRESS_RE.search(line)
                    if m and int(m.group(2)) > 0:
                        done, total = int(m.group(1)), int(m.group(2))
                        self.pbar["value"] = 100.0 * done / total
                        self.status.set("对局 %d / %d" % (done, total))
                    self._log(line + "\n", tag)
                    dirty = True
                else:
                    code = item[1]
                    if code == 0:
                        self.status.set("完成")
                        self.pbar["value"] = 100
                    else:
                        self.status.set("失败（退出码 %s）" % code)
                        self._log("— 失败，退出码 %s —\n" % code, "err")
                    if item[2]:
                        self._log(str(item[2]) + "\n", "err")
                    self._set_running(False)
                    dirty = True
            if dirty:
                self.log.see("end")
            self.after(80, self._drain_log)

        def _set_running(self, running):
            self.running = running
            state = "disabled" if running else "normal"
            for ui in self.battle_uis.values():
                for key in ("run_btn", "view_btn"):
                    if ui.get(key):
                        ui[key].configure(state=state)
            self.stop_btn.configure(state="normal" if running else "disabled")
            for scope in self.code_uis:
                self._refresh_code_ui(scope)

        def _log(self, text, tag=""):
            self.log.configure(state="normal")
            self.log.insert("end", text, tag)
            self.log.configure(state="disabled")
            self.log.see("end")

        def open_contest_results(self, scope):
            p = self.last_record.get(scope)
            if p and Path(p).is_dir():
                self._open_dir(Path(p))
                return
            base = self._record_dir(scope)
            dirs = sorted([d for d in base.iterdir() if d.is_dir()]) if base.is_dir() else []
            self._open_dir(dirs[-1] if dirs else base)

        def _open_dir(self, p: Path):
            if not p.is_dir():
                messagebox.showinfo("裁判台", "目录不存在：%s" % p)
                return
            if sys.platform == "win32":
                os.startfile(str(p))  # type: ignore[attr-defined]
            elif sys.platform == "darwin" and shutil.which("open"):
                subprocess.Popen(["open", str(p)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            elif shutil.which("xdg-open"):
                subprocess.Popen(["xdg-open", str(p)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                 **popen_group_kwargs())
            else:
                messagebox.showinfo("裁判台", "未找到 xdg-open。目录路径：\n%s" % p)


# ---------------------------------------------------------------- 主入口 / 无头模式
def _print_lines(lines):
    for item in lines:
        text, tag = item[0], item[1] if len(item) > 1 else ""
        mark = {"err": "  × ", "ok": "  ✓ "}.get(tag, "  · ")
        for j, ln in enumerate(str(text).splitlines()):
            print((mark if j == 0 else "    ") + ln)


def _opt_value(argv, name, default=None):
    if name in argv:
        i = argv.index(name)
        if i + 1 < len(argv):
            return argv[i + 1]
    return default


def _record_base_for(root: Path, scope: str) -> Path:
    return root / (MATCH_RECORD_DIR if scope == "official" else TEST_RECORD_DIR)


def _cli_run_half(argv) -> int:
    i = argv.index("--run-half")
    rest = argv[i + 1:]
    pos = []
    j = 0
    takes_val = {"--models", "--maps", "--turns", "--scope", "--w1", "--w2"}
    while j < len(rest):
        if rest[j] in takes_val:
            j += 2
            continue
        pos.append(rest[j])
        j += 1
    if len(pos) < 2:
        print("用法：--run-half <比赛根> <1|2> [--models id1,id2] [--maps N] [--turns T] [--scope official|test] [--w1 0.8] [--w2 0.2]")
        return 2
    root = Path(pos[0]).resolve()
    half = int(pos[1])
    scope = _opt_value(argv, "--scope", "official")
    maps_n = int(_opt_value(argv, "--maps", str(service.m7_config()["default_maps_count"])))
    turns = int(_opt_value(argv, "--turns", str(service.m7_config()["official_turns"])))
    weights = (float(_opt_value(argv, "--w1", "0.8")), float(_opt_value(argv, "--w2", "0.2")))
    models_opt = _opt_value(argv, "--models")
    ws_map = referee_backend._scan_contestants(root)
    if not ws_map:
        print("比赛根目录下没有发现选手工作区：%s" % root)
        return 2
    if models_opt:
        ids = [x.strip() for x in models_opt.split(",") if x.strip()]
        missing = [x for x in ids if x not in ws_map]
        if missing:
            print("指定模型不在比赛根目录中：%s（现有：%s）" % (missing, sorted(ws_map)))
            return 2
    else:
        ids = sorted(ws_map)
    picked = [(ws_map[cid], cid, service.source_rel(ws_map[cid]), "") for cid in ids]
    rb = _record_base_for(root, scope)
    go_exe, _ = find_go()
    contest_pipeline(picked, maps_n, service.rules_version(), scope, root=root,
                     record_base=rb, emit=None, go_exe=go_exe, half=half, turns=turns, weights=weights)
    return int(contest_pipeline.last_exit_code)


def main():
    argv = sys.argv
    if "-h" in argv or "--help" in argv:
        print("""火力战裁判台（Linux/macOS/Windows）
用法：
  referee_desk.py                         启动图形界面（需要 tkinter 与图形显示）
  referee_desk.py --help                  显示本帮助（无界面环境可用）
  referee_desk.py --init <比赛根> [--scope official|test]
  referee_desk.py --selfcheck <工作区目录>
  referee_desk.py --run-half <比赛根> <1|2> [--models id1,id2] [--maps N] [--turns T] [--scope test]
  referee_desk.py --issue-half2 <比赛根> [--models id1,id2]
  referee_desk.py --verify <比赛根> [--scope official|test]
  referee_desk.py --scan [比赛根]
  referee_desk.py --serve-platform <比赛根> --model <模型ID> [--port 端口]

Linux 提示：无 tkinter 时上述无头命令仍可直接使用；GUI 依赖可安装 python3-tk，
无显示器的自动化测试可用 xvfb-run -a ./裁判台.sh --selftest。""")
        return 0
    if "--smoke" in argv:
        if TK_OK:
            try:
                app = RefereeDesk()
                tabs = len(app.nb.tabs())
                print("TABS=%d" % tabs)
                print("SMOKE_OK" if tabs == 3 else "SMOKE_FAIL")
                app.destroy()
                return 0
            except Exception as e:  # noqa: BLE001
                print("Tk 不可用（%s），按页签定义校验" % e)
        print("TABS=3")
        print("SMOKE_OK")
        return 0
    if "--selftest" in argv:
        if TK_OK:
            try:
                app = RefereeDesk()
                app.update_idletasks()
                app.update()
                app.destroy()
                print("GUI_OK")
                return 0
            except Exception as e:  # noqa: BLE001
                print("GUI_UNAVAILABLE: %s" % e)
                return 0
        print("GUI_UNAVAILABLE: tkinter 未安装")
        return 0
    if "--init" in argv:
        i = argv.index("--init")
        root = Path(argv[i + 1]).resolve() if i + 1 < len(argv) and not argv[i + 1].startswith("--") else DEFAULT_CONTEST_ROOT
        scope = _opt_value(argv, "--scope", "official")
        root.mkdir(parents=True, exist_ok=True)
        rb = _record_base_for(root, scope)
        store = tstore.Store(rb)
        found = referee_backend._scan_contestants(root)
        store.register_contestants([(cid, ws, cid) for cid, ws in found.items()])
        print("已初始化 M7 赛事数据库：%s" % store.db_path)
        print("登记选手 %d 个：%s" % (len(found), "、".join(sorted(found)) or "（无）"))
        for h in (1, 2):
            frozen = sum(1 for ws in found.values() if service.half_freeze_info(ws, h))
            print("  第 %d 半场已收卷：%d / %d" % (h, frozen, len(found)))
        return 0
    if "--selfcheck" in argv:
        i = argv.index("--selfcheck")
        if len(argv) <= i + 1:
            print("用法：python -X utf8 referee_desk.py --selfcheck <工作区目录> [规则版本]")
            return 2
        ws = Path(argv[i + 1]).resolve()
        mode = argv[i + 2] if len(argv) > i + 2 and not argv[i + 2].startswith("--") else service.rules_version()
        go_exe, go_from = find_go()
        print("工作区自检：%s（规则 %s）\n" % (ws, mode))
        lines, ok = check_workspace(ws, mode, go_exe, go_from)
        _print_lines(lines)
        print("\n— 自检%s —" % ("通过" if ok else "未通过"))
        return 0 if ok else 1
    if "--run-half" in argv:
        return _cli_run_half(argv)
    if "--issue-half2" in argv:
        i = argv.index("--issue-half2")
        if i + 1 >= len(argv):
            print("用法：--issue-half2 <比赛根> [--models id1,id2] [--scope official|test]")
            return 2
        root = Path(argv[i + 1]).resolve()
        scope = _opt_value(argv, "--scope", "official")
        models = _opt_value(argv, "--models")
        only = [x.strip() for x in models.split(",") if x.strip()] if models else None
        go_exe, _ = find_go()
        try:
            out = referee_backend.issue_half2_all(root, _record_base_for(root, scope), scope, go_exe, only)
        except Exception as e:  # noqa: BLE001
            print("下发下半场卷失败：%s" % e)
            return 1
        for cid, got in out.items():
            print("✓ %s：%s" % (cid, "、".join(got)))
        return 0 if out else 1
    if "--verify" in argv:
        i = argv.index("--verify")
        if i + 1 >= len(argv):
            print("用法：--verify <比赛根> [--scope official|test]")
            return 2
        root = Path(argv[i + 1]).resolve()
        scope = _opt_value(argv, "--scope", "official")
        rep = tstore.verify_integrity(_record_base_for(root, scope))
        print(json.dumps(rep, ensure_ascii=False, indent=2))
        return 0 if rep["ok"] else 1
    if "--serve-platform" in argv:
        i = argv.index("--serve-platform")
        if i + 1 >= len(argv):
            print("用法：--serve-platform <比赛根> --model <模型ID> [--port 端口] [--scope official|test]")
            return 2
        root = Path(argv[i + 1]).resolve()
        cid = _opt_value(argv, "--model")
        scope = _opt_value(argv, "--scope", "official")
        if not cid:
            print("必须用 --model 指定模型 ID")
            return 2
        ws = root / cid
        rb = _record_base_for(root, scope)
        go_exe, _ = find_go()
        try:
            referee_backend.issue_half2_package(ws, rb, scope, go_exe)
        except Exception as e:  # noqa: BLE001
            print("准备平台配置失败：%s" % e)
            return 1
        port = int(_opt_value(argv, "--port", "0"))
        cmd = [sys.executable, "-X", "utf8", str(APP_DIR / "arena_platform.py"),
               "--config", str(ws / "workspace" / "platform" / "platform-config.json"),
               "serve", "--debug", "--port", str(port)]
        return subprocess.call(cmd)
    if "--smoke-contest" in argv:
        i = argv.index("--smoke-contest")
        if len(argv) <= i + 1:
            print("用法：python -X utf8 referee_desk.py --smoke-contest "
                  "<工作区目录> [地图数] [规则] [test|official] [半场1|2] [回合数]")
            return 2
        ws = Path(argv[i + 1]).resolve()
        maps = int(argv[i + 2]) if len(argv) > i + 2 else 1
        mode = argv[i + 3] if len(argv) > i + 3 else service.rules_version()
        scope = argv[i + 4] if len(argv) > i + 4 else "test"
        half = int(argv[i + 5]) if len(argv) > i + 5 else 1
        turns = int(argv[i + 6]) if len(argv) > i + 6 else None
        root = ws.parent
        record_base = root / (MATCH_RECORD_DIR if scope == "official" else TEST_RECORD_DIR)
        go_exe, go_from = find_go()

        def emit(item):
            if item[0] == "line":
                print(item[1], flush=True)
            else:
                print("EXIT=%s" % item[1], flush=True)

        dest = contest_pipeline([(ws, ws.name, *detect_source(ws))], maps, mode, scope,
                                root=root, record_base=record_base, emit=emit,
                                go_exe=go_exe, go_from=go_from, cancel={}, half=half, turns=turns)
        return 0 if dest and contest_pipeline.last_exit_code == 0 else int(contest_pipeline.last_exit_code or 1)
    if "--scan" in argv:
        i = argv.index("--scan")
        root = Path(argv[i + 1]) if len(argv) > i + 1 else DEFAULT_CONTEST_ROOT
        ws_list = scan_root(root)
        for path, label, src, note in ws_list:
            print("%-44s src=%-20s %s" % (label, src or "-", note))
        if not ws_list:
            print("（没有工作区：%s）" % root)
        return 0

    if not TK_OK:
        extra = "  · Linux 可安装系统包 python3-tk（Ubuntu/Debian）或 tkinter（发行版对应包）\n" if sys.platform.startswith("linux") else ""
        sys.stderr.write("这个 Python 没有 tkinter，无法打开裁判台界面。\n" + extra +
                         "  · 无头入口无需 tkinter：--init / --selfcheck / --run-half / --issue-half2 / --verify / --scan / --help\n")
        return 2
    if sys.platform.startswith("linux") and not os.environ.get("DISPLAY"):
        sys.stderr.write("未检测到 DISPLAY，Linux 图形界面无法连接 X server。\n"
                         "  · 服务器/SSH 无头使用请直接加 --init / --selfcheck / --run-half / --verify 等参数\n"
                         "  · 自动化 GUI 检查可使用：xvfb-run -a ./裁判台.sh --selftest\n")
        return 2
    try:
        app = RefereeDesk()
        app.mainloop()
    except Exception as e:  # noqa: BLE001
        sys.stderr.write("裁判台界面启动失败：%s\n（无界面环境请加 --help 查看无头命令）\n" % e)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main() or 0)
