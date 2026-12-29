#!/usr/bin/env bash
# Firefight referee desk launcher for Linux / macOS (works in headless mode too).
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
export PYTHONUTF8=1
export PYTHONIOENCODING=utf-8

PY_BIN=""
for candidate in python3 python; do
  if command -v "$candidate" >/dev/null 2>&1; then
    PY_BIN="$candidate"
    break
  fi
done
if [[ -z "$PY_BIN" ]]; then
  echo "[referee_desk] 未找到 Python 3：请先安装 python3（无头 CLI 不需要 tkinter）。" >&2
  exit 127
fi

exec "$PY_BIN" -X utf8 "$SCRIPT_DIR/referee_desk.py" "$@"
