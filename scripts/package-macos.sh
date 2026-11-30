#!/bin/sh
# Builds dist/Orbyte.dmg on a Mac: Orbyte.app for Apple silicon and Intel
# (universal), with the orbyte command-line tool inside it
# (Contents/Resources/bin/orbyte), and a drag-to-Applications window.
# The app is signed ad hoc, not notarized (that needs a paid Apple
# Developer ID), so the first open needs Open Anyway in System Settings.
# Needs Xcode or its Command Line Tools, and Go.
# Usage: scripts/package-macos.sh v0.3.1
set -eu
VERSION=${1:?usage: scripts/package-macos.sh vX.Y.Z}
V=${VERSION#v}
cd "$(dirname "$0")/.."
mkdir -p dist
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
APP="$WORK/stage/Orbyte.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources/bin" "$WORK/Orbyte.iconset"

# The orbyte tool, for both CPUs in one file.
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/yashsrivastavv/orbyte/internal/daemon.Version=$V" \
    -o "$WORK/orbyte-$arch" ./cmd/orbyte
done
lipo -create -output "$APP/Contents/Resources/bin/orbyte" "$WORK/orbyte-amd64" "$WORK/orbyte-arm64"

# The window, for both CPUs.
for t in arm64-apple-macos12 x86_64-apple-macos12; do
  swiftc -O -swift-version 5 -target "$t" -framework Cocoa -framework WebKit \
    desktop/macos/main.swift -o "$WORK/Orbyte-$t"
done
lipo -create -output "$APP/Contents/MacOS/Orbyte" "$WORK/Orbyte-arm64-apple-macos12" "$WORK/Orbyte-x86_64-apple-macos12"

cp desktop/macos/Info.plist "$APP/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $V" "$APP/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleVersion $V" "$APP/Contents/Info.plist"

for s in 16 32 128 256 512; do
  sips -z "$s" "$s" assets/logo.png --out "$WORK/Orbyte.iconset/icon_${s}x${s}.png" >/dev/null
  d=$((s * 2))
  sips -z "$d" "$d" assets/logo.png --out "$WORK/Orbyte.iconset/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$WORK/Orbyte.iconset" -o "$APP/Contents/Resources/Orbyte.icns"

# Ad-hoc signature: the inner tool first, then the app around it.
codesign --force --sign - "$APP/Contents/Resources/bin/orbyte"
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"

ln -s /Applications "$WORK/stage/Applications"
rm -f dist/Orbyte.dmg
hdiutil create -volname "Orbyte $V" -srcfolder "$WORK/stage" -ov -format UDZO dist/Orbyte.dmg >/dev/null
echo "Built dist/Orbyte.dmg"
