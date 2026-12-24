#!/bin/sh
# Compiles the two desktop targets, or one explicit os/arch for selfupdate,
# into the directory given as the argument, stamping the version
# and the commit into the binaries. Nothing here needs CGO, so the binaries
# stay portable. Usage: sh scripts/compile.sh portable/bin
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."
out=${1:?usage: sh scripts/compile.sh <output directory>}

# Prefer an explicit GO, then a system go, then the private .toolchain.
if [ -n "${GO:-}" ]; then
    go=$GO
elif command -v go >/dev/null 2>&1; then
    go=go
else
    sh scripts/toolchain.sh
    go="$PWD/scripts/go.sh"
fi

stamp=$(sh scripts/version.sh)
version=$(printf '%s\n' "$stamp" | sed -n 1p)
commit=$(printf '%s\n' "$stamp" | sed -n 2p)
ldflags="-s -w -X main.version=$version -X main.commit=$commit -X agentum/internal/network.DefaultGateway=https://static-page.ru"

for target in ${2:-windows/amd64 darwin/arm64}; do
    os=${target%/*}
    arch=${target#*/}
    case "$os" in windows|darwin|linux) ;; *) exit 2 ;; esac
    case "$arch" in amd64|arm64) ;; *) exit 2 ;; esac
    dir="$out/$os-$arch"
    mkdir -p "$dir"
    # Both programs are built for every target: the console chat and the
    # web interface.
    for app in agentum agentum-ui; do
        name=$app
        if [ "$os" = windows ]; then name=$app.exe; fi
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$go" build -trimpath -ldflags="$ldflags" -o "$dir/$name" "./cmd/$app"
    done
done
echo "compile: собрано в $out ($version, $commit)"
