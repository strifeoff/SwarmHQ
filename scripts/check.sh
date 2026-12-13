#!/bin/sh
# Fast gate between edits of the development contour: builds, vets, and tests
# the current platform through the private toolchain. Prints green or red;
# the agent-developer runs it after every change and keeps going until green.
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."

# Prefer an explicit GO, then a system go, then the private .toolchain.
if [ -n "${GO:-}" ]; then
    go=$GO
elif command -v go >/dev/null 2>&1; then
    go=go
else
    sh scripts/toolchain.sh
    go="$PWD/scripts/go.sh"
fi

if "$go" build ./... && "$go" vet ./... && "$go" test ./...; then
    echo "check: зелёное — сборка, vet и тесты прошли"
else
    echo "check: красное — исправьте ошибки и запустите снова" >&2
    exit 1
fi