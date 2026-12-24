#!/bin/sh
# Promotes a dev build into the stable contour: compiles the current target into
# build/staging, waits for the running stable instance to exit (its lock file
# in the state directory of the workspace), then swaps the files of
# portable/bin for the current platform in place. The swap goes through a
# temporary file and rename inside the target directory, so a reader never
# sees half a file; on Windows a running .exe cannot be written over at all,
# which is why the script waits for the exit instead of overwriting.
#
# Usage: sh scripts/selfupdate.sh [--no-wait] [--restart] [аргументы бинарника]
#   --no-wait   не ждать выхода стабильного инстанса
#   --restart   после подмены запустить новый бинарник с аргументами
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."

no_wait=
restart=
while [ $# -gt 0 ]; do
    case $1 in
    --no-wait) no_wait=1 ;;
    --restart) restart=1 ;;
    *) break ;;
    esac
    shift
done

os=$(uname -s | tr 'A-Z' 'a-z')
case $os in
mingw* | msys* | cygwin*) os=windows ;;
esac
arch=$(uname -m)
case $arch in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
esac
sh scripts/compile.sh build/staging "$os/$arch"
name=agentum
[ "$os" = windows ] && name=agentum.exe
target="portable/bin/$os-$arch"

# wait_stable blocks while a living process holds the lock of the stable
# contour in the state directory of the workspace; the repository root is
# where the stable instance is normally started from.
wait_stable() {
    [ -z "$no_wait" ] || return 0
    for lock in .agentum/lock .agentum-stable/lock; do
        [ -f "$lock" ] || continue
        pid=$(tr -dc '0-9' <"$lock" 2>/dev/null || true)
        [ -n "$pid" ] || continue
        while kill -0 "$pid" 2>/dev/null; do
            echo "selfupdate: стабильный контур ещё работает (PID $pid) — ждём выхода (или --no-wait)"
            sleep 1
        done
        return 0
    done
}

wait_stable

# The swap: copy into a temporary file of the target directory, then rename
# over the old one — both inside one directory, so the rename is atomic.
mkdir -p "$target"
for app in agentum agentum-ui; do
    src_name=$app
    [ "$os" = windows ] && src_name=$app.exe
    src="build/staging/$os-$arch/$src_name"
    dst="$target/$src_name"
    tmp="$dst.tmp.$$"
    cp "$src" "$tmp"
    chmod +x "$tmp" 2>/dev/null || true
    mv -f "$tmp" "$dst"
done
echo "selfupdate: $target обновлён"

if [ -n "$restart" ]; then
    exec "./$target/$name" "$@"
fi
