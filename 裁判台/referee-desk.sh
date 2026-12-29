#!/usr/bin/env bash
# ASCII filename alias for 裁判台.sh.
set -euo pipefail
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
exec "$SCRIPT_DIR/裁判台.sh" "$@"
