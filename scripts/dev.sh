#!/bin/sh
# Runs the dev contour: builds both programs for the current platform into
# build/dev with the version stamp, and starts the CLI on the dev contour.
# The first argument --ui starts the web interface instead of the chat. Other
# arguments pass through to a normal start (-config, -project, -workspace,
# ...), so every restart of this script carries the freshest code — that is
# the loop of the dev contour. The stable contour is untouched: its state
# lives in .agentum, the dev one in .agentum-dev.
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."

# The first argument --ui or -ui starts the web interface instead of the chat.
target=agentum
case "${1-}" in
    --ui|-ui) target=agentum-ui; shift ;;
esac

# Prefer an explicit GO, then a system go, then the private .toolchain.
if [ -n "${GO:-}" ]; then
    go=$GO
elif command -v go >/dev/null 2>&1; then
    go=go
else
    sh scripts/toolchain.sh
    go="$PWD/scripts/go.sh"
fi

os=$(uname -s | tr 'A-Z' 'a-z')
case $os in
mingw* | msys* | cygwin*) os=windows ;;
esac
arch=$(uname -m)
case $arch in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
esac

stamp=$(sh scripts/version.sh)
version=$(printf '%s\n' "$stamp" | sed -n 1p)
commit=$(printf '%s\n' "$stamp" | sed -n 2p)
ldflags="-s -w -X main.version=$version -X main.commit=$commit"

dir="build/dev/$os-$arch"
mkdir -p "$dir"
for name in agentum agentum-ui; do
    out=$name
    if [ "$os" = windows ]; then out=$name.exe; fi
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$go" build -trimpath -ldflags="$ldflags" -o "$dir/$out" "./cmd/$name"
done
echo "dev: собрано в $dir ($version, $commit)"

exec "$dir/$target" -contour dev "$@"