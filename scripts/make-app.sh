#!/bin/sh
# Creates Agentum.app at the project root: a double-clickable macOS app that
# opens the interface without a terminal window. The app is a thin launcher —
# its executable runs Start.command from the project root, so the settings
# creation, the binary resolution, and the exec all stay in that one script.
# Re-run it (or sh scripts/build.sh) after moving the project, because the
# launcher finds the root relative to itself.
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."
root=$PWD

case $(uname -s) in
    Darwin) : ;;
    *)
        echo "make-app: Agentum.app нужен только macOS (сейчас $(uname -s)) — пропускаю"
        exit 0
        ;;
esac

version=$(head -n 1 VERSION 2>/dev/null | tr -d ' \t\r')
[ -n "$version" ] || version=0.1.0

app="$root/Agentum.app"
lsregister=/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister

# The launcher: the project root is three levels up from Contents/MacOS, and
# Start.command there owns everything about the start, so the interface opens
# as a plain app with no terminal attached.
launcher=$(
    cat <<'LAUNCH'
#!/bin/sh
set -eu
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH= cd -- "$here/../../.." && pwd)
cd "$root"
exec sh "$root/Start.command" "$@"
LAUNCH
)

# An unchanged bundle is left alone. Replacing it on disk while LaunchServices
# and the running app still hold the old one leaves a stale pairing, and that
# is what makes a later start launch a process that never gets going — so the
# bundle is rebuilt only when its content actually changes.
if [ -f "$app/Contents/MacOS/Agentum" ]; then
    current=$(cat "$app/Contents/MacOS/Agentum")
    if [ "$current" = "$launcher" ] && grep -q "<string>$version</string>" "$app/Contents/Info.plist" 2>/dev/null; then
        echo "app: $app — уже собран ($version)"
        exit 0
    fi
fi

rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"

cat > "$app/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key><string>Agentum</string>
	<key>CFBundleIdentifier</key><string>ai.agentum.desktop</string>
	<key>CFBundleName</key><string>Agentum</string>
	<key>CFBundleDisplayName</key><string>Agentum</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>$version</string>
	<key>CFBundleVersion</key><string>$version</string>
	<key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
	<key>LSMinimumSystemVersion</key><string>12.0</string>
	<key>NSHighResolutionCapable</key><true/>
	<key>LSUIElement</key><false/>
	<key>NSAppTransportSecurity</key>
	<dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict>
</plist>
EOF

# The launcher is written from the same content the check above compared.
printf '%s\n' "$launcher" > "$app/Contents/MacOS/Agentum"
chmod +x "$app/Contents/MacOS/Agentum"

# Let LaunchServices notice the bundle (name, version); best-effort, it is
# only a convenience and its absence does not stop the app from running.
if [ -x "$lsregister" ]; then
    "$lsregister" -f "$app" >/dev/null 2>&1 || true
fi

echo "app: $app — двойной клик открывает интерфейс без терминала"
