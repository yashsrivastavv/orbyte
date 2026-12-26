#!/bin/sh
# Builds dist/Orbyte-Setup.exe, the Windows installer, on Linux. It holds
# Orbyte.exe (desktop/windows): the tray icon that runs the daemon in WSL.
# One build for all PCs: Windows on ARM runs it too.
# Not code-signed, so SmartScreen warns on the first run.
# Needs Go, ImageMagick, binutils-mingw-w64-x86-64 and nsis.
# Usage: scripts/package-windows.sh v0.3.1
set -eu
VERSION=${1:?usage: scripts/package-windows.sh vX.Y.Z}
V=${VERSION#v}
cd "$(dirname "$0")/.."
mkdir -p dist
WORK=$(mktemp -d)
SYSO=desktop/windows/zz_windows_amd64.syso
trap 'rm -rf "$WORK" "$SYSO"' EXIT
# Windows wants four numbers: 1.2.3 is 1.2.3.0; anything after a dash goes.
NUM=$(echo "$V" | sed 's/-.*//').0
case "$NUM" in *[!0-9.]*|.*) NUM=0.0.0.0 ;; esac

# Icon 1 is Orbyte's; icon 2, with a dot, shows while an agent needs you.
for s in 16 20 24 32 40 48 64 256; do
  convert assets/logo.png -resize "${s}x${s}" "$WORK/a$s.png"
  r=$((s / 4)); c=$((s - r - 1))
  convert "$WORK/a$s.png" -fill '#1b1630' -draw "circle $c,$c $c,$((c + r))" \
    -fill '#ff9f43' -draw "circle $c,$c $c,$((c + r * 3 / 4))" "$WORK/b$s.png"
done
convert "$WORK"/a16.png "$WORK"/a20.png "$WORK"/a24.png "$WORK"/a32.png "$WORK"/a40.png "$WORK"/a48.png "$WORK"/a64.png "$WORK"/a256.png "$WORK/orbyte.ico"
convert "$WORK"/b16.png "$WORK"/b20.png "$WORK"/b24.png "$WORK"/b32.png "$WORK"/b40.png "$WORK"/b48.png "$WORK"/b64.png "$WORK/needs.ico"
cp desktop/windows/app.manifest "$WORK/"
cat > "$WORK/app.rc" <<RC
1 ICON "orbyte.ico"
2 ICON "needs.ico"
1 24 "app.manifest"
1 VERSIONINFO
FILEVERSION $(echo "$NUM" | tr . ,)
PRODUCTVERSION $(echo "$NUM" | tr . ,)
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "040904b0"
    BEGIN
      VALUE "FileDescription", "Orbyte"
      VALUE "ProductName", "Orbyte"
      VALUE "ProductVersion", "$V"
      VALUE "FileVersion", "$V"
      VALUE "CompanyName", "Yash Srivastava"
      VALUE "OriginalFilename", "Orbyte.exe"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x409, 1200
  END
END
RC
(cd "$WORK" && x86_64-w64-mingw32-windres --preprocessor=cat app.rc -O coff -o app.syso)
cp "$WORK/app.syso" "$SYSO"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -H windowsgui -X main.Version=$V" -o "$WORK/Orbyte.exe" ./desktop/windows
makensis -V2 "-DOUT=$PWD/dist/Orbyte-Setup.exe" "-DEXE=$WORK/Orbyte.exe" "-DICON=$WORK/orbyte.ico" \
  "-DVERSION=$V" "-DVI=$NUM" desktop/windows/installer.nsi
ls -l dist/Orbyte-Setup.exe
