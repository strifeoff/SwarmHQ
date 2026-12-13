#!/bin/sh
# Installs a private Go toolchain inside .toolchain, so the project builds with
# no system-wide Go, no sudo, and nothing written outside the project folder.
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."
dir="$PWD/.toolchain"

# Keep even the counters the go command writes under $HOME inside the project.
mkdir -p "$dir/home"
if [ -z "${AGENTUM_KEEP_HOME:-}" ]; then
    HOME="$dir/home"
    export HOME
fi

version=${AGENTUM_GO_VERSION:-go1.25.0}
base=${AGENTUM_GO_BASE:-https://dl.google.com/go}
known=go1.25.0
# Official sha256 of the pinned version, so a mirror cannot substitute the
# archive. AGENTUM_GO_SHA256 overrides; an unpinned version is taken as is.
sha_darwin_amd64=5bd60e823037062c2307c71e8111809865116714d6f6b410597cf5075dfd80ef
sha_darwin_arm64=544932844156d8172f7a28f77f2ac9c15a23046698b6243f633b0a0b00c0749c
sha_linux_amd64=2852af0cb20a13139b3448992e69b868e50ed0f8a1e5940ee1de9e19a123b613
sha_linux_arm64=05de75d6994a2783699815ee553bd5a9327d8b79991de36e38b66862782f54ae

os=$(uname -s | tr 'A-Z' 'a-z')
arch=$(uname -m)
case $arch in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
esac
case $os/$arch in
darwin/amd64 | darwin/arm64 | linux/amd64 | linux/arm64) ;;
*)
    echo "toolchain: automatic install covers macOS and Linux (amd64, arm64); on other systems put Go into .toolchain/go yourself." >&2
    exit 1
    ;;
esac

if [ -x "$dir/go/bin/go" ] && [ "$("$dir/go/bin/go" version 2>/dev/null)" = "go version $version $os/$arch" ]; then
    exit 0
fi

expected=${AGENTUM_GO_SHA256:-}
if [ -z "$expected" ] && [ "$version" = "$known" ]; then
    case $os/$arch in
    darwin/amd64) expected=$sha_darwin_amd64 ;;
    darwin/arm64) expected=$sha_darwin_arm64 ;;
    linux/amd64) expected=$sha_linux_amd64 ;;
    linux/arm64) expected=$sha_linux_arm64 ;;
    esac
fi

file="$version.$os-$arch.tar.gz"
archive="$dir/tmp/$file"
if [ ! -s "$archive" ]; then
    command -v curl >/dev/null 2>&1 || {
        echo "toolchain: curl is required to download $file." >&2
        exit 1
    }
    echo "toolchain: downloading $file into .toolchain ..."
    mkdir -p "$dir/tmp"
    curl -fL --retry 3 -o "$archive.part" "$base/$file"
    mv "$archive.part" "$archive"
fi

if [ -n "$expected" ]; then
    if command -v shasum >/dev/null 2>&1; then
        got=$(shasum -a 256 "$archive" | cut -d' ' -f1)
    elif command -v sha256sum >/dev/null 2>&1; then
        got=$(sha256sum "$archive" | cut -d' ' -f1)
    else
        got=$expected
        echo "toolchain: no sha256 tool found, the archive is not verified." >&2
    fi
    if [ "$got" != "$expected" ]; then
        rm -f "$archive"
        echo "toolchain: checksum of $file does not match $expected." >&2
        exit 1
    fi
fi

rm -rf "$dir/go.new" "$dir/go.old"
mkdir -p "$dir/go.new"
tar -xzf "$archive" -C "$dir/go.new" --strip-components=1
[ -x "$dir/go.new/bin/go" ] || {
    echo "toolchain: $file does not contain a usable go binary." >&2
    exit 1
}
if [ -d "$dir/go" ]; then
    mv "$dir/go" "$dir/go.old"
fi
mv "$dir/go.new" "$dir/go"
if ! "$dir/go/bin/go" version; then
    mv "$dir/go.old" "$dir/go" 2>/dev/null || true
    echo "toolchain: the installed toolchain does not run." >&2
    exit 1
fi
rm -rf "$dir/go.old" "$dir/tmp"