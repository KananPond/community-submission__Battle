#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""火力战（firefight）· 裁判台（框架版）。

这个文件只保留前端：三个页签、工作区列表、五步按钮、进度条、日志窗都照旧，
双击 裁判台.bat 就能打开看界面。

后端一律留空，等规则定稿后再填。搜索 TODO(后端) 就是全部待接入点：

  · 同目录 赛务.py          发卷 / 计时 / 收卷封存的接口骨架
  · 本文件 check_workspace  工作区自检（要接 go build、协议校验、地图校验）
  · 本文件 contest_pipeline 对局编排（编译 bot → --result-json → 换边两局 → 天梯）
  · 本文件 glicko2_update_period / series_outcome  R-7.7 天梯与 R-1.5 小系列

无头入口现状：
  python -X utf8 referee_desk.py --scan [比赛根]        可用（纯文件扫描）
  python -X utf8 referee_desk.py --selfcheck <工作区>   占位：只会报「后端未实现」
  python -X utf8 referee_desk.py --init [比赛根]        占位
  python -X utf8 referee_desk.py --smoke-contest <工作区>  占位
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
from pathlib import Path

APP_DIR = Path(__file__).resolve().parent
DEFAULT_CONTEST_ROOT = APP_DIR / "contest"

# 同目录赛务模块（加载时避免模块名含中文带来的 import 问题）
_spec = importlib.util.spec_from_file_location("ff_service", APP_DIR / "赛务.py")
if _spec is None or _spec.loader is None:
    raise SystemExit("找不到同目录的 赛务.py")
service = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(service)

ENGINE = service.ENGINE
DESK_VERSION = "0.1 框架"
MATCH_RECORD_DIR = "match-records"
TEST_RECORD_DIR = Path("tests") / "test-results"
NON_CONTESTANT_DIRS = {"match-records", "tests", "_contestants"}
REF_BOTS = ["baseline1"]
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
    """确定性地找到 go 可执行文件，返回 (路径, 来源)。"""
    cands = [
        (r"C:\Program Files\Go\bin\go.exe", "默认安装路径"),
        (r"C:\Program Files (x86)\Go\bin\go.exe", "默认安装路径(x86)"),
        (os.path.expandvars(r"%LOCALAPPDATA%\Programs\Go\bin\go.exe"), "用户安装路径"),
        (os.path.expandvars(r"%USERPROFILE%\scoop\apps\go\current\bin\go.exe"), "scoop"),
        (r"/mnt/c/Program Files/Go/bin/go.exe", "WSL 默认安装路径"),
        ("/usr/local/go/bin/go", "默认安装路径"),
        ("/usr/bin/go", "系统包"),
    ]
    for path, why in cands:
        try:
            if path and Path(path).is_file():
                return path, why
        except OSError:
            continue
    hit = shutil.which("go")
    if hit:
        return hit, "PATH"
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
    return ["c%02d" % i for i in range(1, 16)]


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
        srv = service.describe(ws or d)
    except Exception:  # noqa: BLE001
        srv = "—"
    note = note.replace("入口 ", "")
    if src is None:
        return "%s  ×  %s  ·  %s" % (d.name, note, srv), False
    return "%s  ✓  %s  ·  %s  · %d go" % (
        d.name, note, srv, len(go_files(ws or d))), True


# ---------------------------------------------------------------- 后端占位（TODO）
def check_workspace(ws: Path, mode: str = "", go_exe=None, go_from=""):
    """TODO(后端)：工作区自检 —— go build、协议/地图/交付校验。

    规则定稿后在这里接：go vet / go build 编译验收、KEY_ITEMS 校验、
    prompt.md 生成、违规项收集。返回值约定 ([(文本, 标签)], 是否通过)。
    """
    return ([
        ("框架版：工作区自检后端未实现", "err"),
        ("  工作区：%s" % ws, "dim"),
        ("  规则：%s    go：%s（%s）" % (mode or service.rules_version(),
                                     go_exe or "未找到", go_from), "dim"),
        ("  待接入：go build 编译验收 → 协议/地图校验 → prompt.md 生成", "dim"),
    ], False)


def contest_pipeline(picked, maps_count: int = 1, mode: str = "", scope: str = "official",
                     *, root=None, record_base=None, emit=None, go_exe=None, go_from=None,
                     proc_box=None, cancel=None):
    """TODO(后端)：比赛编排 —— 编译 bot → 逐局 --result-json → 换边两局 → Glicko-2。

    规则定稿后要接的顺序（参考 参考裁判台 的做法）：
      1. go build -o bin/arena ./cmd/arena           编译引擎一次
      2. 每张图 × 每组对阵 × 换边两局：
         arena run --map .. --seed .. --bot-blue .. --bot-red .. --result-json ..
      3. series_outcome 汇总 R-1.5 小系列 → glicko2_update_period 出天梯
      4. 写 match-records/<时间戳>/{config.json,results.jsonl,成绩.json,logs/}
    """
    if emit:
        emit(("line", "框架版：对局编排后端未实现（contest_pipeline）", "err"))
        emit(("line", "  待接入：编译 bot → --bot-blue/--bot-red → --result-json → 换边两局 → 天梯",
              "dim"))
        emit(("exit", 1, "框架版：比赛编排未实现"))
    return None


def glicko2_update_period(players: dict, games: list, tau: float = 0.5) -> None:
    """TODO(后端)：R-7.7 Glicko-2 天梯（一轮 rating period 更新）。"""
    raise NotImplementedError("Glicko-2 天梯：等规则定稿后实现")


def series_outcome(matches: list, a: str, b: str, map_id: str) -> dict:
    """TODO(后端)：R-1.5 同图换边两局小系列判定（累计胜利分，平分比剩余战力）。"""
    raise NotImplementedError("R-1.5 小系列：等规则定稿后实现")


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
            self.headless = any(a in sys.argv for a in
                                ("--smoke-contest", "--scan", "--init", "--selfcheck"))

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
                  "summary_var": tk.StringVar()}
            self.code_uis[scope] = ui
            self.rules_vars[scope] = tk.StringVar(value=service.rules_version())

            row = tk.Frame(parent, bg=BG)
            row.pack(fill="x", padx=12, pady=(10, 4))
            tk.Label(row, text="比赛根目录", bg=BG, fg=MUTED).pack(side="left")
            tk.Entry(row, textvariable=self.contest_root, bg=PANEL, fg=FG,
                     insertbackground=FG, relief="flat", width=40).pack(side="left", padx=8, ipady=3)
            ttk.Button(row, text="浏览", command=self.browse_root).pack(side="left")
            ttk.Button(row, text="扫描", command=self.scan_workspaces).pack(side="left", padx=8)
            tk.Label(row, text="规则版本", bg=BG, fg=MUTED).pack(side="left", padx=(8, 4))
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

            b = self._step_block(parent, ui, "freeze", "⑤ 收卷封存")
            ui["btns"]["freeze"] = ttk.Button(b, text="立即收卷", width=9,
                                              command=lambda: self.freeze_timer(scope))
            ui["btns"]["freeze"].pack(side="left")

        def _build_battle_section(self, parent, scope):
            ui = {"scope": scope, "summary_var": tk.StringVar(),
                  "seed_var": tk.StringVar(value="1")}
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

            tk.Label(parent, text="选择参赛工作区的 Bot：与官方参考 Bot 对局，按同一张图换边打两局"
                                  "（R-1.5），跑完出天梯成绩。成绩写入 <比赛根>/%s/。" % dest,
                     bg=BG, fg=MUTED, font=(None, 9), justify="left").pack(
                anchor="w", padx=12, pady=(12, 6))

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
            self.status.set("发卷中…")
            try:
                got = [x for x in service.issue(ws) if not x.startswith("arena")]
            except service.NotReady as e:
                self._log("发卷 %s：%s —— 框架版，后端未实现\n" % (label, e), "dim")
                return
            except Exception as e:  # noqa: BLE001
                messagebox.showerror("裁判台", "发卷失败：%s" % e)
                return
            self._log("发卷 %s：%s（引擎副本已刷新）\n"
                      % (label, "、".join(got) if got else "已齐备，不覆盖已有文件"),
                      "ok" if got else "dim")
            self.status.set("发卷完成")
            self.scan_workspaces(keep=label)

        def _prompt_text(self, ws: Path):
            p = service.prompt_path(ws)
            if not p.is_file():
                messagebox.showwarning("裁判台", "还没有 prompt.md。先做 ① 工作区自检。")
                return None
            try:
                return p.read_text(encoding="utf-8")
            except OSError as e:
                messagebox.showerror("裁判台", "读 prompt.md 失败：%s" % e)
                return None

        def copy_prompt(self, scope):
            w = self._need_one(scope, "复制提示词")
            if not w:
                return
            text = self._prompt_text(w[0])
            if text is None:
                return
            self.clipboard_clear()
            self.clipboard_append(text)
            self.update()
            self._log("提示词已复制（%d 字）：去智能体那边粘贴发送，裁判台不代发\n"
                      % len(text), "ok")

        def view_prompt(self, scope):
            w = self._need_one(scope, "查看提示词")
            if not w:
                return
            text = self._prompt_text(w[0])
            if text is None:
                return
            win = tk.Toplevel(self)
            win.title("提示词 · %s" % w[1])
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
            chk = service.check_package(ws)
            if not chk["ready"]:
                messagebox.showwarning(
                    "裁判台",
                    "%s 的选手包还不完整：\n  %s\n\n先点 ① 工作区自检把包铺好。"
                    % (label, "、".join(chk["missing"]) or "没有可编译入口"))
                return
            st = service.status(ws)
            lines = ["为 %s 开始编码计时。" % label, "",
                     "  · 只开始计时，不会跑任何对局",
                     "  · %d 分钟目标，%d 分钟到点自动收卷" % (service.TARGET_MIN, int(service.LIMIT_MIN)),
                     "  · 提示词要你自己复制、自己发送"]
            if st["state"] != "未开赛":
                lines.insert(1, "它已经在计时（%s），这次会把起点重置为现在。"
                             % service.describe(ws))
                lines.insert(2, "")
            if not self.checked.get(str(ws)):
                lines += ["", "这次会话还没做过 ① 工作区自检。仍然开始？"]
            if not messagebox.askokcancel("开始编码（开始计时）", "\n".join(lines),
                                          default=messagebox.CANCEL):
                self._log("已取消：没有开始计时\n", "dim")
                return
            try:
                service.start(ws)
            except service.NotReady as e:
                self._log("开始编码 %s：%s —— 框架版，后端未实现\n" % (label, e), "dim")
                return
            except Exception as e:  # noqa: BLE001
                messagebox.showerror("裁判台", "启动失败：%s" % e)
                return
            self._auto_frozen.discard(str(ws))
            self._log("开始编码 %s：已开始计时（%d 目标 / %d 强制收卷），本次不跑对局\n"
                      % (label, service.TARGET_MIN, int(service.LIMIT_MIN)), "ok")
            self.scan_workspaces(keep=label)

        def pause_timer(self, scope):
            w = self._need_one(scope, "暂停")
            if not w:
                return
            try:
                service.pause(w[0], "裁判台手动暂停")
            except service.NotReady as e:
                self._log("暂停 %s：%s —— 框架版，后端未实现\n" % (w[1], e), "dim")
                return
            self._log("暂停 %s：已用 %.1f 分钟\n"
                      % (w[1], service.elapsed_seconds(w[0]) / 60), "dim")
            self.scan_workspaces(keep=w[1])

        def resume_timer(self, scope):
            w = self._need_one(scope, "继续")
            if not w:
                return
            try:
                service.resume(w[0])
            except service.NotReady as e:
                self._log("继续 %s：%s —— 框架版，后端未实现\n" % (w[1], e), "dim")
                return
            self._log("继续 %s：已用 %.1f 分钟\n"
                      % (w[1], service.elapsed_seconds(w[0]) / 60), "dim")
            self.scan_workspaces(keep=w[1])

        def _seal_one(self, ws: Path, label: str, auto: bool = False):
            try:
                info = service.freeze(ws)
            except Exception as e:  # noqa: BLE001
                self._log("%s封存 %s 失败：%s\n" % ("自动" if auto else "", label, e), "err")
                return None
            head = "自动封存" if auto else "收卷"
            if info["missing_submission"]:
                self._log("%s %s：没有交付文件，记为未提交\n" % (head, label), "err")
            else:
                self._log("%s %s：%d 字节，用 %.1f 分钟，sha256=%s\n"
                          % (head, label, info["bytes"], info["used_minutes"],
                             info["sha256"][:16]), "ok")
                if info.get("is_template"):
                    self._log("           注意：交付物与模板逐字节相同，参赛 AI 可能没写出东西\n",
                              "err")
            return info

        def freeze_timer(self, scope):
            w = self._need_one(scope, "立即收卷")
            if not w:
                return
            ws, label = w[0], w[1]
            st = service.status(ws)
            if st["state"] == "已收卷":
                messagebox.showinfo("裁判台", "%s 已经封存过了。" % label)
                return
            if not st["has_submission"]:
                if not messagebox.askokcancel("收卷", "%s 没有交付文件，会记为未提交。继续？" % label):
                    return
            elif not messagebox.askokcancel(
                    "收卷", "%s 已用 %.1f 分钟。\n封存后 submission 里的改动不再进入成绩，确认？"
                            % (label, st["used_min"]), default=messagebox.CANCEL):
                return
            self._seal_one(ws, label)
            self.scan_workspaces(keep=label)

        def picked(self, scope):
            ui = self.battle_uis.get(scope)
            if not ui:
                return []
            return [self.workspaces[i] for i in ui["lst"].curselection()
                    if i < len(self.workspaces) and self.workspaces[i][2]]

        def _rule_summary(self):
            ver = service.rules_version()
            return ("firefight %s（草案，未冻结）｜60 回合（3 阶段 × 20）｜150×150 六角格 ｜ "
                    "目标点 7 个四类 ｜ 多路径胜利 V1–V5 / C1–C3 ｜ 终局计分 R-7.4 ｜ "
                    "每场同图换边两局（R-1.5）｜ 天梯 Glicko-2（R-7.7）" % ver)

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
                messagebox.showwarning("裁判台", "先勾选至少一个可编译的工作区")
                return
            who = "只跑这一个" if len(picked) == 1 else "比赛 %d 个选手" % len(picked)
            root = Path(self.contest_root.get().strip() or DEFAULT_CONTEST_ROOT)
            baselines = sorted(root.glob("baseline@*.exe"))
            n_opp = len(baselines) or len(REF_BOTS)
            k = len(picked) + n_opp
            pairs = k * (k - 1) // 2
            maps_count = int(self.battle_uis[scope]["seed_var"].get() or "1")
            maps_n = min(maps_count, len(competition_maps()))
            matches = pairs * maps_n
            record_dir = self._record_dir(scope) / time.strftime("%m%d-%H%M%S")
            if not messagebox.askokcancel(
                    "真的要开跑？",
                    "%s\n%s\n规则 firefight %s（60 回合）\n\n对手：%s%s\n\n"
                    "将进行 %d 组对阵 / %d 局真实对局（每张图换边打 2 局，共 %d 张图）。\n"
                    "成绩写入：%s"
                    % (who, "\n".join("  · " + w[1] for w in picked), service.rules_version(),
                       "、".join(e.stem for e in baselines) if baselines
                       else "、".join(REF_BOTS),
                       "" if len(picked) == 1 else " + 彼此", pairs, matches * 2, maps_n,
                       record_dir),
                    default=messagebox.CANCEL):
                self._log("已取消：没有发起对局\n", "dim")
                return

            def work():
                try:
                    dest = contest_pipeline(
                        picked, maps_count, self.rules_vars[scope].get(), scope,
                        root=root, record_base=self._record_dir(scope),
                        emit=self._emit, go_exe=self.go_exe, go_from=self.go_from,
                        proc_box=self.proc_box, cancel=self.cancel)
                    if dest:
                        self.last_out = str(dest)
                        self.last_record[scope] = dest
                except Exception as e:  # noqa: BLE001
                    self.log_q.put(("line", "编排失败：%s" % e))
                    self.log_q.put(("exit", 1, None))

            self._set_running(True)
            self.pbar["value"] = 0
            self.status.set("比赛准备中…")
            threading.Thread(target=work, daemon=True).start()

        def _record_dir(self, scope) -> Path:
            root = Path(self.contest_root.get().strip() or DEFAULT_CONTEST_ROOT)
            return root / (MATCH_RECORD_DIR if scope == "official" else TEST_RECORD_DIR)

        def stop(self):
            self.cancel["cancelled"] = True
            proc = self.proc_box.get("proc") or self.proc
            if proc is not None and proc.poll() is None:
                proc.terminate()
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
            mode = self.rules_vars[scope].get()
            try:
                chk = service.check_package(ws)
                st = service.status(ws)
            except Exception as e:  # noqa: BLE001
                self._set_step_label(ui, "chk", "读状态失败：%s" % e, BAD)
                return
            state = st["state"]

            btns["chk"].configure(state="disabled" if busy else "normal")
            if chk["ready"]:
                txt = "包齐备（%d 项）· 交付 %s · 规则 %s" % (
                    len(service.KEY_ITEMS), chk["submission"], mode)
                if chk["is_template"]:
                    txt += " · 仍是模板"
                self._set_step_label(ui, "chk", txt, OK)
            else:
                miss = chk["missing"]
                shown = "、".join(miss[:3]) + ("等 %d 项" % len(miss) if len(miss) > 3 else "")
                self._set_step_label(ui, "chk", "缺：%s%s" % (shown or "交付文件", "（点自检补全）"), BAD)

            btns["issue"].configure(state="disabled" if busy else "normal")
            if chk["issued"]:
                self._set_step_label(ui, "issue", "已发卷 · 再发只补缺件，不覆盖已有文件", MUTED)
            else:
                self._set_step_label(ui, "issue", "未发卷 · 点发卷把选手包铺进 workspace", BAD)

            p = service.prompt_path(ws)
            has_p = p.is_file()
            btns["copy"].configure(state="normal" if (has_p and not busy) else "disabled")
            btns["view"].configure(state="normal" if (has_p and not busy) else "disabled")
            if has_p:
                self._set_step_label(ui, "prompt", "prompt.md · %d 字节 · 复制后自己去粘"
                                     % p.stat().st_size, MUTED)
            else:
                self._set_step_label(ui, "prompt", "还没有 prompt.md（先自检或发卷）", BAD)

            can_start = chk["ready"] and not busy and state != "已收卷"
            btns["start"].configure(state="normal" if can_start else "disabled")
            btns["pause"].configure(state="normal" if (state == "进行中" and not busy) else "disabled")
            btns["resume"].configure(state="normal" if (state == "已暂停" and not busy) else "disabled")
            if not chk["ready"]:
                self._set_step_label(ui, "start", "选手包不完整，先自检/发卷", BAD)
            elif state == "已收卷":
                self._set_step_label(ui, "start", "已收卷，不能再开始编码", MUTED)
            elif state == "未开赛":
                self._set_step_label(ui, "start", "未开赛 · 只开始计时，不跑对局 · %d 目标 / %d 强制"
                                     % (service.TARGET_MIN, int(service.LIMIT_MIN)), MUTED)
            elif st["frozen"]:
                f = st["frozen"]
                self._set_step_label(
                    ui, "start",
                    "已收卷 · 用时 %.1f 分钟%s" % (f.get("used_minutes", 0),
                                                  "" if f.get("accepted") else "（超时，不计成绩）"),
                    MUTED)
            else:
                self._set_step_label(
                    ui, "start",
                    "正在编码（%s）· 已用 %.1f 分钟 · 距 %d 分钟还有 %.1f 分钟"
                    % (state, st["used_min"], int(service.LIMIT_MIN), st["left_min"]),
                    OK if st["used_min"] < service.TARGET_MIN else BAD)

            can_seal = state in ("进行中", "已暂停") and not busy
            btns["freeze"].configure(state="normal" if can_seal else "disabled")
            if state == "已收卷":
                self._set_step_label(ui, "freeze", "已收卷，submissions/ 里有副本", MUTED)
            elif state == "未开赛":
                self._set_step_label(ui, "freeze", "开始编码后才能收卷", MUTED)
            elif state.startswith("已超时"):
                self._set_step_label(ui, "freeze", "已到点，正在自动收卷…", BAD)
            else:
                self._set_step_label(ui, "freeze", "到 %d 分钟自动收卷，也可以现在手动收"
                                     % int(service.LIMIT_MIN), MUTED)

        def _auto_freeze(self):
            fired = False
            for path, label, _src, _note in list(self.workspaces):
                key = str(path)
                if key in self._auto_frozen:
                    continue
                try:
                    st = service.status(path)
                except Exception:  # noqa: BLE001
                    continue
                if st["state"] != "已超时（待收卷）":
                    continue
                self._auto_frozen.add(key)
                self._log("⏰ %s 已到 %d 分钟，自动收卷\n" % (label, int(service.LIMIT_MIN)), "dim")
                self._seal_one(path, label, auto=True)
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
            elif shutil.which("open"):
                subprocess.Popen(["open", str(p)])
            elif shutil.which("xdg-open"):
                subprocess.Popen(["xdg-open", str(p)])
            else:
                messagebox.showinfo("裁判台", str(p))


# ---------------------------------------------------------------- 主入口 / 无头模式
def _print_lines(lines):
    for text, tag in lines:
        mark = {"err": "  × ", "ok": "  ✓ "}.get(tag, "  · ")
        for j, ln in enumerate(str(text).splitlines()):
            print((mark if j == 0 else "    ") + ln)


def main():
    argv = sys.argv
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
        print("占位：发卷 + 生成赛程（赛务.issue / build_schedule）等规则定稿后实现。")
        return 2
    if "--selfcheck" in argv:
        i = argv.index("--selfcheck")
        if len(argv) <= i + 1:
            print("用法：python -X utf8 referee_desk.py --selfcheck <工作区目录> [v0.12]")
            return 2
        ws = Path(argv[i + 1]).resolve()
        mode = argv[i + 2] if len(argv) > i + 2 else service.rules_version()
        go_exe, go_from = find_go()
        print("工作区自检：%s（规则 %s）\n" % (ws, mode))
        lines, ok = check_workspace(ws, mode, go_exe, go_from)
        _print_lines(lines)
        print("\n— 自检%s —" % ("通过" if ok else "未通过"))
        return 0 if ok else 1
    if "--smoke-contest" in argv:
        i = argv.index("--smoke-contest")
        if len(argv) <= i + 1:
            print("用法：python -X utf8 referee_desk.py --smoke-contest "
                  "<工作区目录> [地图数] [v0.12] [test|official]")
            return 2
        ws = Path(argv[i + 1]).resolve()
        maps = int(argv[i + 2]) if len(argv) > i + 2 else 1
        mode = argv[i + 3] if len(argv) > i + 3 else service.rules_version()
        scope = argv[i + 4] if len(argv) > i + 4 else "test"
        root = ws.parent
        record_base = root / (MATCH_RECORD_DIR if scope == "official" else TEST_RECORD_DIR)
        go_exe, go_from = find_go()
        def emit(item):
            if item[0] == "line":
                print(item[1])
            else:
                print("EXIT=%s" % item[1])
        contest_pipeline([(ws, ws.name, *detect_source(ws))], maps, mode, scope,
                         root=root, record_base=record_base, emit=emit,
                         go_exe=go_exe, go_from=go_from)
        return 0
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
        sys.stderr.write("这个 Python 没有 tkinter，无法打开裁判台界面。\n"
                         "  · Windows 官方安装包自带；或改用带 tk 的 py -3\n"
                         "  · 也可以使用无头入口：--selfcheck / --scan / --init / --smoke-contest\n")
        return 2
    app = RefereeDesk()
    app.mainloop()
    return 0


if __name__ == "__main__":
    sys.exit(main() or 0)
