#!/bin/sh
# Runs the private Go toolchain with every cache, module path and temporary
# directory inside .toolchain, so nothing is written to the user home or to
# system locations. Usage: sh scripts/go.sh build ./...
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."
root=$PWD
dir="$root/.toolchain"

sh "$root/scripts/toolchain.sh"

export GOROOT="$dir/go"
export PATH="$GOROOT/bin:$PATH"
export GOPATH="$dir/gopath"
export GOMODCACHE="$GOPATH/pkg/mod"
export GOCACHE="$dir/cache"
export GOTMPDIR="$dir/gotmp"
# Never fetch another toolchain and never look at a parent workspace.
export GOTOOLCHAIN=local
export GOWORK=off
# The go command also keeps small counters under $HOME; keep them here too.
# AGENTUM_KEEP_HOME=1 leaves the real home alone.
if [ -z "${AGENTUM_KEEP_HOME:-}" ]; then
    export HOME="$dir/home"
fi
mkdir -p "$GOCACHE" "$GOMODCACHE" "$GOTMPDIR" "$HOME"
exec "$GOROOT/bin/go" "$@"