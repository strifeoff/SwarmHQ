#!/bin/sh
set -eu
CDPATH= cd -- "$(dirname -- "$0")"

case $(uname -s) in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) echo "Unsupported operating system: $(uname -s)" >&2; exit 1 ;;
esac
case $(uname -m) in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
# Under Rosetta, uname reports x86_64 even on Apple Silicon.
if [ "$os/$arch" = darwin/amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null)" = 1 ]; then
    arch=arm64
fi
# The first argument --ui or -ui starts the web interface instead of the chat.
app=agentum
case "${1-}" in
    --ui|-ui) app=agentum-ui; shift ;;
esac
exec "./bin/$os-$arch/$app" "$@"
