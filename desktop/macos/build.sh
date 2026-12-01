#!/bin/sh
# Builds Orbyte.app and installs it, so there is only ever one copy:
#   - builds in a temporary folder (Spotlight does not list it)
#   - quits Orbyte if it is open
#   - removes older copies (ORBYTE.app / Orbyte.app in /Applications and
#     ~/Applications, and the old desktop/macos/build folder)
#   - installs to /Applications (or ~/Applications if that is not writable)
#     and opens it
# Needs the Swift compiler from Xcode or the Command Line Tools
# (xcode-select --install).
#
# Usage: desktop/macos/build.sh            build, install, open
#        desktop/macos/build.sh --no-open  build and install only
set -eu
cd "$(dirname "$0")"
OPEN=1
[ "${1:-}" = "--no-open" ] && OPEN=0

WORK=$(mktemp -d "${TMPDIR:-/tmp}/orbyte-app.XXXXXX")
trap 'rm -rf "$WORK"' EXIT
APP="$WORK/Orbyte.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$WORK/Orbyte.iconset"

echo "Building Orbyte.app…"
swiftc -O -swift-version 5 -framework Cocoa -framework WebKit main.swift -o "$APP/Contents/MacOS/Orbyte"
cp Info.plist "$APP/Contents/Info.plist"

LOGO=../../assets/icon-macos.png
for s in 16 32 128 256 512; do
  sips -z "$s" "$s" "$LOGO" --out "$WORK/Orbyte.iconset/icon_${s}x${s}.png" >/dev/null
  d=$((s * 2))
  sips -z "$d" "$d" "$LOGO" --out "$WORK/Orbyte.iconset/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$WORK/Orbyte.iconset" -o "$APP/Contents/Resources/Orbyte.icns"
codesign --force --sign - "$APP" >/dev/null 2>&1 || true   # ad-hoc signature for local use

# Quit a running copy (old or new name) so it can be replaced.
osascript -e 'quit app "Orbyte"' >/dev/null 2>&1 || true
osascript -e 'quit app "ORBYTE"' >/dev/null 2>&1 || true
sleep 1

DEST=/Applications
if [ ! -w "$DEST" ]; then
  DEST="$HOME/Applications"
  mkdir -p "$DEST"
fi

# Remove every older copy, whatever its name or folder.
for dir in /Applications "$HOME/Applications"; do
  for name in Orbyte.app ORBYTE.app; do
    if [ -e "$dir/$name" ]; then
      rm -rf "$dir/$name" 2>/dev/null || echo "Could not remove $dir/$name (remove it by hand)."
    fi
  done
done
rm -rf build   # the folder older versions of this script built into

ditto "$APP" "$DEST/Orbyte.app"
# Tell Launch Services and Spotlight about the new copy right away.
LSREG=/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister
[ -x "$LSREG" ] && "$LSREG" -f "$DEST/Orbyte.app" >/dev/null 2>&1 || true
mdimport "$DEST/Orbyte.app" >/dev/null 2>&1 || true

echo "Installed $DEST/Orbyte.app"
if [ "$OPEN" = 1 ]; then
  open "$DEST/Orbyte.app"
fi
