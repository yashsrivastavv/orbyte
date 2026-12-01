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

# The icon: a rounded tile with transparent corners and a soft shadow, on
# Apple's 1024 grid (assets/icon-macos.png).
for s in 16 32 128 256 512; do
  sips -z "$s" "$s" assets/icon-macos.png --out "$WORK/Orbyte.iconset/icon_${s}x${s}.png" >/dev/null
  d=$((s * 2))
  sips -z "$d" "$d" assets/icon-macos.png --out "$WORK/Orbyte.iconset/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$WORK/Orbyte.iconset" -o "$APP/Contents/Resources/Orbyte.icns"

# Ad-hoc signature: the inner tool first, then the app around it.
codesign --force --sign - "$APP/Contents/Resources/bin/orbyte"
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"

rm -f dist/Orbyte.dmg
# A designed install window (assets/dmg: "Drag Orbyte to Applications", an
# arrow, the first-open tip) when create-dmg is installed (brew install
# create-dmg); otherwise a plain window with an Applications link.
if command -v create-dmg >/dev/null 2>&1; then
  tiffutil -cathidpicheck assets/dmg/background.png assets/dmg/background@2x.png -out "$WORK/background.tiff"
  # The window is 660x420 inside; the extra height is the title bar.
  if create-dmg \
      --volname "Orbyte $V" \
      --volicon "$APP/Contents/Resources/Orbyte.icns" \
      --background "$WORK/background.tiff" \
      --window-pos 200 120 --window-size 660 448 \
      --icon-size 112 --text-size 13 \
      --icon "Orbyte.app" 170 206 --hide-extension "Orbyte.app" \
      --app-drop-link 490 206 \
      dist/Orbyte.dmg "$WORK/stage"; then
    echo "Built dist/Orbyte.dmg"
    exit 0
  fi
  echo "create-dmg failed; building a plain disk image instead" >&2
  rm -f dist/Orbyte.dmg
fi
ln -s /Applications "$WORK/stage/Applications"
hdiutil create -volname "Orbyte $V" -srcfolder "$WORK/stage" -ov -format UDZO dist/Orbyte.dmg >/dev/null
echo "Built dist/Orbyte.dmg"
