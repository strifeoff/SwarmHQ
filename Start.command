#!/bin/sh
# Double-click start of Agentum: opens the web interface in role-chat mode — a
# fresh chat where you add roles from the interface, each with a provider and a
# model picked from dropdowns, and the main role delegates tasks to the others.
# The settings file is created when missing and the workspace is this folder, so
# the first start needs nothing but this file. Use --selfdev to run the
# self-development project instead (the agent edits its own repository on the
# dev contour), --cli for the console chat, --check to report the plan and
# change nothing. Arguments after the script flags go to the program.
set -eu
CDPATH= cd -- "$(dirname -- "$0")"

die() {
    echo "$@" >&2
    echo
    printf 'Нажмите Enter, чтобы закрыть окно... '
    read -r _ || true
    exit 1
}

# The script flags come first; everything after them goes to the program.
app=agentum-ui
check=0
selfdev=0
keep=0
while [ $# -gt 0 ]; do
    case "$1" in
        --check) check=1; shift ;;
        --cli) app=agentum; shift ;;
        --selfdev) selfdev=1; shift ;;
        --keep-terminal) keep=1; shift ;;
        *) break ;;
    esac
done

case $(uname -s) in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) die "Неподдерживаемая операционная система: $(uname -s)" ;;
esac
case $(uname -m) in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) die "Неподдерживаемая архитектура: $(uname -m)" ;;
esac
# Under Rosetta, uname reports x86_64 even on Apple Silicon.
if [ "$os/$arch" = darwin/amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null)" = 1 ]; then
    arch=arm64
fi

# The handoff: Finder opens a .command file in Terminal, and the terminal
# window is exactly what the application start exists to avoid — it stays on
# screen with "[Process completed]" long after the interface is used. So when
# Terminal ran this script, the run is passed to Agentum.app, a process started
# by launchd with no terminal attached, and the window closes itself. The
# application runs this same script, which then sees no terminal and starts the
# program for real. AGENTUM_NO_HANDOFF=1 or --keep-terminal keeps the run in
# this terminal instead — that is what you want when reading the logs.
handoff() {
    [ "$os" = darwin ] || return 1
    [ "$keep" = 0 ] || return 1
    [ "$check" = 0 ] || return 1
    case "${AGENTUM_NO_HANDOFF-}" in 1) return 1 ;; esac
    # The run this script hands over carries the marker: without the check the
    # handed-over copy would see the terminal it inherited and hand over again,
    # which loops until the machine runs out of processes.
    case "${AGENTUM_HANDOFF-}" in 1) return 1 ;; esac
    [ "${TERM_PROGRAM-}" = Apple_Terminal ] || return 1
    [ -f scripts/make-app.sh ] || return 1
    # The application is created only when it is missing: rebuilding it here
    # would delete the bundle a running start lives in, and the registration
    # that `open` resolves through goes stale with every rebuild. A bundle that
    # needs rebuilding is scripts/build.sh or make-app.sh work, not a start.
    [ -d Agentum.app ] || sh scripts/make-app.sh >/dev/null 2>&1
    [ -d Agentum.app ] || return 1
    if [ "$selfdev" = 1 ]; then
        appargs="--selfdev"
    elif [ "$app" = agentum ]; then
        appargs="--cli"
    else
        appargs=""
    fi
    # An already running interface is brought forward instead of being started
    # twice: the second instance would meet the contour lock and refuse, and a
    # refusal nobody sees is worse than a window that simply appears.
    if app_is_up; then
        # shellcheck disable=SC2086
        open Agentum.app --args $appargs >/dev/null 2>&1 || true
        close_terminal
        exit 0
    fi
    # The bundle executable is started directly, detached: it needs no
    # registration and it is the same program the app runs. The marker goes
    # with it because it inherits this terminal's environment — without the
    # marker the copy would see the terminal and hand over again, looping.
    # shellcheck disable=SC2086
    AGENTUM_HANDOFF=1 nohup "./Agentum.app/Contents/MacOS/Agentum" $appargs >/dev/null 2>&1 &
    close_terminal
    exit 0
}

# app_is_up reports whether an interface is already running in this contour.
# The interface records its own process identifier when it starts, so the check
# is exact: the identifier is there and the process behind it lives. Matching
# process names instead would report any command line that happens to mention
# the program, and a record left by a killed run is not a running interface.
app_is_up() {
    dir=.agentum
    if [ "$selfdev" = 1 ]; then
        dir=.agentum-dev
    fi
    [ -f "$dir/ui.pid" ] || return 1
    pid=$(head -n 1 "$dir/ui.pid" 2>/dev/null | tr -d ' \t\r')
    case "$pid" in
        '' | *[!0-9]*) return 1 ;;
    esac
    kill -0 "$pid" 2>/dev/null
}

# close_terminal puts the window that opened this script away. Terminal refuses
# to close a window while a process of its own is still running in it, and this
# script is exactly that process — so the close is asked for once the script has
# left, from a copy detached from the window. Terminal may still prefer to ask
# the user, and then the window stays with the line below; that is Terminal's
# own rule, not a failure of the start.
close_terminal() {
    echo "Agentum запущен в окне приложения; это окно можно закрыть."
    (
        sleep 1
        osascript -e 'tell application "Terminal" to close front window' >/dev/null 2>&1 || true
    ) >/dev/null 2>&1 &
}

handoff || true

# The optional secrets.env holds the API keys of the providers as export
# lines (export OPENAI_API_KEY=...), so the double-click start has them too.
# The file is gitignored and never part of the repository; protect it with
# chmod 600. The providers reference the keys by the variable name only.
if [ -f secrets.env ]; then
    . ./secrets.env
fi

portable_bin="portable/bin/$os-$arch/$app"
release=build/releases/Agentum-macos-arm64.zip
use_release=0
if [ "$os-$arch/$app" = darwin-arm64/agentum-ui ] && [ -f "$release" ] &&
    { [ ! -x "$portable_bin" ] || [ "$release" -nt "$portable_bin" ]; }; then
    use_release=1
fi

# --check reports what the start would do and changes nothing.
if [ "$check" = 1 ]; then
    [ -f settings.json ] && echo "settings.json: есть" || echo "settings.json: будет создан (endpoint http://127.0.0.1:11434/v1, провайдер lan)"
    if [ "$selfdev" = 1 ]; then
        echo "режим: саморазработка — проект selfdev.json, контур dev"
        [ -f selfdev.json ] && echo "selfdev.json: есть" || echo "selfdev.json: НЕТ — саморазработка не запустится" >&2
        if [ -d .git ]; then
            echo ".git: есть"
        elif command -v git >/dev/null 2>&1; then
            echo ".git: будет создан (git init)"
        else
            echo ".git: НЕТ, и команды git нет — саморазработка откажется запускаться" >&2
        fi
    else
        echo "режим: чат ролей — роли добавляются в интерфейсе, контур stable"
        echo "рабочая область: . (файловые инструменты ролей ограничены этим каталогом)"
    fi
    if [ "$use_release" = 1 ]; then
        echo "программа: $release"
    elif [ -x "$portable_bin" ]; then
        echo "программа: $portable_bin"
    elif [ -x "build/dev/$os-$arch/$app" ]; then
        echo "программа: build/dev/$os-$arch/$app"
    else
        echo "программа: будет собрана (sh scripts/dev.sh) в build/dev"
    fi
    exit 0
fi

# The settings file is created with a sane default on the first start; the
# providers and the models are managed from the interface afterwards.
if [ ! -f settings.json ]; then
    cat > settings.json <<'EOF'
{
  "model": "lan/main",
  "providers": [
    {
      "name": "lan",
      "endpoint": "http://127.0.0.1:11434/v1",
      "models": []
    }
  ]
}
EOF
    echo "Создан settings.json с настройкой по умолчанию (сервер http://127.0.0.1:11434/v1)."
    echo "Адрес сервера — в settings.json; провайдеры и модели — в интерфейсе."
fi

# The self-development project needs its specification and a git repository:
# every change of the agent's own code needs a committed state to return to.
if [ "$selfdev" = 1 ]; then
    [ -f selfdev.json ] || die "Рядом со скриптом нет selfdev.json — запускайте из корня репозитория Agentum."
    if [ ! -d .git ]; then
        if command -v git >/dev/null 2>&1; then
            git init -q
            echo "Выполнен git init: саморазработка требует git-репозиторий; сделайте первый коммит."
        else
            echo "Внимание: нет каталога .git и команды git — саморазработка откажется запускаться; установите git." >&2
        fi
    fi
fi

# The program is taken from the portable build, then from the dev build; when
# nothing is built yet, the dev script builds the current platform and starts
# it, which is the same loop the dev contour is made of.
bin="$portable_bin"
if [ "$use_release" = 1 ]; then
    # Keep the repository workspace and settings when using its existing launcher.
    bin=build/runtime/darwin-arm64/agentum-ui
    mkdir -p "${bin%/*}"
    if [ ! -x "$bin" ] || [ "$release" -nt "$bin" ]; then
        tmp=$(mktemp "$bin.XXXXXX")
        trap 'rm -f "$tmp"' EXIT
        /usr/bin/unzip -p "$release" Agentum.app/Contents/MacOS/Agentum > "$tmp"
        chmod 755 "$tmp"
        mv -f "$tmp" "$bin"
        trap - EXIT
    fi
fi
if [ ! -x "$bin" ]; then
    bin="build/dev/$os-$arch/$app"
fi
if [ ! -x "$bin" ]; then
    if [ "$app" = agentum-ui ]; then
        exec sh scripts/dev.sh --ui "$@"
    fi
    exec sh scripts/dev.sh "$@"
fi

if [ "$selfdev" = 1 ]; then
    exec "./$bin" -config settings.json -project selfdev.json -contour dev "$@"
fi
# Role chat: no specification, the roles live in roles.json next to the
# settings and are edited from the interface; the workspace is this folder so
# the roles' file tools reach the project.
exec "./$bin" -config settings.json -workspace . "$@"
