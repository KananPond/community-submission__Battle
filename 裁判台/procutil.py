# -*- coding: utf-8 -*-
"""跨平台子进程整树终止与带墙钟超时的纯 CLI 执行工具（纯标准库）。"""

from __future__ import annotations

import os
import signal
import subprocess
import tempfile
import time
from pathlib import Path


def popen_group_kwargs() -> dict:
    """让被托管命令自成进程组/会话，避免超时清理波及裁判台自身。"""
    if os.name == "nt":
        return {"creationflags": getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0)}
    return {"start_new_session": True}


def _descendants(root_pid: int) -> list[int]:
    """返回 root_pid 的后代（不依赖 PGID，兼容子进程另起进程组的情况）。"""
    rows: list[tuple[int, int]] = []
    try:
        out = subprocess.run(["ps", "-eo", "pid=,ppid="], capture_output=True, text=True, timeout=3).stdout
        for line in out.splitlines():
            parts = line.split()
            if len(parts) == 2 and parts[0].isdigit() and parts[1].isdigit():
                rows.append((int(parts[0]), int(parts[1])))
    except Exception:  # noqa: BLE001
        return []
    children: dict[int, list[int]] = {}
    for pid, ppid in rows:
        children.setdefault(ppid, []).append(pid)
    found: list[int] = []
    stack = list(children.get(root_pid, []))
    while stack:
        pid = stack.pop()
        if pid == root_pid or pid in found:
            continue
        found.append(pid)
        stack.extend(children.get(pid, []))
    found.reverse()  # 先杀孙进程，再杀子进程
    return found


def kill_process_tree(proc: subprocess.Popen | None) -> None:
    if proc is None or proc.pid <= 1:
        return
    pid = int(proc.pid)
    try:
        if os.name == "nt":
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(pid)],
                           capture_output=True, timeout=15)
        else:
            own_pgid = os.getpgrp()
            for child_pid in _descendants(pid):
                try:
                    os.kill(child_pid, signal.SIGKILL)
                except OSError:
                    pass
            try:
                pgid = os.getpgid(pid)
                if pgid > 1 and pgid != own_pgid:
                    os.killpg(pgid, signal.SIGKILL)
            except OSError:
                pass
        if proc.poll() is None:
            proc.kill()
    except Exception:  # noqa: BLE001
        pass


def run_process_tree(argv: list[str], timeout: float, cwd: str | None = None,
                     log_path: str | Path | None = None, cancel: dict | None = None,
                     proc_box: dict | None = None) -> tuple[int, bool, bool, str]:
    """执行命令并防止 stdout 管道塞满；返回 (退出码, 是否超时, 是否取消, 输出尾部)。"""
    if log_path:
        Path(log_path).parent.mkdir(parents=True, exist_ok=True)
    logf = open(log_path, "w+b") if log_path else tempfile.TemporaryFile()
    proc: subprocess.Popen | None = None
    timed_out = False
    cancelled = False
    try:
        proc = subprocess.Popen(
            argv, cwd=cwd, stdout=logf, stderr=subprocess.STDOUT, **popen_group_kwargs()
        )
        if proc_box is not None:
            proc_box["proc"] = proc
        start = time.monotonic()
        while proc.poll() is None:
            if cancel and cancel.get("cancelled"):
                cancelled = True
                kill_process_tree(proc)
                break
            if time.monotonic() - start > timeout:
                timed_out = True
                kill_process_tree(proc)
                break
            time.sleep(0.1)
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            kill_process_tree(proc)
            proc.wait(timeout=5)
        logf.flush()
        logf.seek(0)
        data = logf.read()
        text = data.decode("utf-8", errors="replace")
        return int(proc.returncode), timed_out, cancelled, text[-4000:]
    finally:
        if proc_box is not None:
            proc_box.pop("proc", None)
        if proc is not None and proc.poll() is None:
            kill_process_tree(proc)
        logf.close()
