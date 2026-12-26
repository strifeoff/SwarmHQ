#!/bin/sh
set -eu
CDPATH= cd -- "$(dirname -- "$0")"
export PATH="/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin:$PATH"
command -v python3 >/dev/null 2>&1 || { echo "Для сборки нужен Python 3.9 или новее." >&2; exit 1; }
exec python3 -B scripts/package-network.py --build-mac
