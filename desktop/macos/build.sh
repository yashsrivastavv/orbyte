#!/bin/sh
# Builds Orbyte.app with the Swift compiler from Xcode or the Command Line
# Tools (xcode-select --install). Usage: desktop/macos/build.sh
set -eu
cd "$(dirname "$0")"
APP=build/Orbyte.app
rm -rf build
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" build/Orbyte.iconset

swiftc -O -swift-version 5 -framework Cocoa -framework WebKit main.swift -o "$APP/Contents/MacOS/Orbyte"
cp Info.plist "$APP/Contents/Info.plist"

LOGO=../../assets/logo.png
for s in 16 32 128 256 512; do
  sips -z "$s" "$s" "$LOGO" --out "build/Orbyte.iconset/icon_${s}x${s}.png" >/dev/null
  d=$((s * 2))
  sips -z "$d" "$d" "$LOGO" --out "build/Orbyte.iconset/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns build/Orbyte.iconset -o "$APP/Contents/Resources/Orbyte.icns"

codesign --force --sign - "$APP" >/dev/null 2>&1 || true   # ad-hoc signature for local use

echo "Built desktop/macos/$APP"
echo "Install it with: cp -R desktop/macos/$APP /Applications/"
