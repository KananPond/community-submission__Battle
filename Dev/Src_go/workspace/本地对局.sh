#!/usr/bin/env bash
# Linux / macOS local match launcher (LF line endings, executable).
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
GO_BIN="${GO_BIN:-go}"
export PYTHONUTF8=1

if ! command -v "$GO_BIN" >/dev/null 2>&1; then
  echo "[firefight] 未找到 Go 编译器：请把 go 加入 PATH，或用 GO_BIN=/path/to/go 指定。" >&2
  exit 1
fi

mkdir -p .local-build replays
echo "[1/3] 编译本地 arena..."
(
  cd arena
  "$GO_BIN" build -o ../.local-build/arena ./cmd/arena
)

echo "[2/3] 编译 bot（优先 submission/，否则 bot/）..."
BOT_DIR="bot"
shopt -s nullglob
submission_go=()
for f in submission/*.go; do
  if [[ "$f" != *_test.go ]]; then
    submission_go+=("$f")
  fi
done
if (( ${#submission_go[@]} > 0 )); then
  BOT_DIR="submission"
fi
"$GO_BIN" build -o .local-build/mybot "./$BOT_DIR"

echo "[3/3] 运行 20 回本地对局并生成回放 HTML..."
ARENA="$SCRIPT_DIR/.local-build/arena"
BOT_ARGS=(--bot-blue "$SCRIPT_DIR/.local-build/mybot")
[[ -f orbat.json ]] && BOT_ARGS+=(--orbat-blue "$SCRIPT_DIR/orbat.json")
[[ -f deployment.json ]] && BOT_ARGS+=(--deployment-blue "$SCRIPT_DIR/deployment.json")

"$ARENA" run --map-dir arena/Maps --map d01-demerthin "${BOT_ARGS[@]}" \
  --turns 20 --record replays/local.json
"$ARENA" replay --in replays/local.json --html replays/local.html --verify
echo "完成。回放查看器：$SCRIPT_DIR/replays/local.html"
