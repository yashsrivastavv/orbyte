#!/bin/sh
# Installs (or updates) Orbyte from the latest GitHub release.
#
#   curl -fsSL https://github.com/yashsrivastavv/orbyte/releases/latest/download/install.sh | sh
#
# macOS: downloads Orbyte.dmg, checks it against the release's SHA256SUMS,
#   puts Orbyte.app in /Applications and links `orbyte` into /usr/local/bin.
#   A file fetched by curl is not quarantined, so macOS opens the app without
#   the "could not verify" warning a browser download gets.
# Debian/Ubuntu: downloads the .deb for this machine and installs it with apt
#   (asks for your password).
# Other Linux: puts the `orbyte` binary in ~/.local/bin and adds Orbyte to
#   your app menu.
#
# ORBYTE_VERSION=v0.3.4 picks a release; ORBYTE_NO_OPEN=1 does not open it.
set -eu

REPO=yashsrivastavv/orbyte
if [ -n "${ORBYTE_VERSION:-}" ]; then
  BASE="https://github.com/$REPO/releases/download/$ORBYTE_VERSION"
else
  BASE="https://github.com/$REPO/releases/latest/download"
fi

say() { printf '\033[1;35m›\033[0m %s\n' "$*"; }
die() { printf '\033[1;31mx\033[0m %s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "Orbyte's installer needs $1"; }

need curl
TMP=$(mktemp -d "${TMPDIR:-/tmp}/orbyte-install.XXXXXX")
MNT=
# Detach the disk image first: rm cannot remove a mounted, read-only volume.
cleanup() {
  if [ -n "$MNT" ]; then hdiutil detach -quiet "$MNT" 2>/dev/null || hdiutil detach -force -quiet "$MNT" 2>/dev/null || true; fi
  rm -rf "$TMP"
}
trap cleanup EXIT

fetch() { curl -fSL --retry 3 --progress-bar -o "$TMP/$1" "$BASE/$1" || die "could not download $1"; }

# check NAME: compare a downloaded file with the release's SHA256SUMS.
check() {
  [ -f "$TMP/SHA256SUMS" ] || curl -fsSL --retry 3 -o "$TMP/SHA256SUMS" "$BASE/SHA256SUMS" || die "could not download SHA256SUMS"
  want=$(awk -v f="$1" '{ n=$2; sub(/^\*/, "", n); sub(/^\.\//, "", n); if (n == f) print $1 }' "$TMP/SHA256SUMS")
  [ -n "$want" ] || die "SHA256SUMS does not list $1"
  if command -v sha256sum >/dev/null 2>&1; then got=$(sha256sum "$TMP/$1" | awk '{print $1}')
  else got=$(shasum -a 256 "$TMP/$1" | awk '{print $1}'); fi
  [ "$got" = "$want" ] || die "$1 does not match its checksum; not installing it"
}

case "$(uname -s)" in
Darwin)
  need hdiutil
  say "Downloading Orbyte for macOS…"
  fetch Orbyte.dmg
  check Orbyte.dmg
  osascript -e 'quit app "Orbyte"' >/dev/null 2>&1 || true
  osascript -e 'quit app "ORBYTE"' >/dev/null 2>&1 || true
  MNT="$TMP/mnt"
  mkdir -p "$MNT"
  hdiutil attach -nobrowse -readonly -quiet -mountpoint "$MNT" "$TMP/Orbyte.dmg" || die "could not open Orbyte.dmg"
  DEST=/Applications
  [ -w "$DEST" ] || DEST="$HOME/Applications"
  mkdir -p "$DEST"
  say "Installing Orbyte.app in ${DEST}…"
  rm -rf "$DEST/Orbyte.app" "$DEST/ORBYTE.app"
  ditto "$MNT/Orbyte.app" "$DEST/Orbyte.app"
  hdiutil detach -quiet "$MNT" || true
  MNT=
  xattr -dr com.apple.quarantine "$DEST/Orbyte.app" 2>/dev/null || true
  BIN="$DEST/Orbyte.app/Contents/Resources/bin/orbyte"
  # The orbyte command for Terminal.
  if [ -w /usr/local/bin ] || { [ ! -e /usr/local/bin ] && [ -w /usr/local ]; }; then
    mkdir -p /usr/local/bin && ln -sf "$BIN" /usr/local/bin/orbyte
  elif [ -t 1 ] || [ -r /dev/tty ]; then
    say "Linking orbyte into /usr/local/bin (your password, once)…"
    sudo mkdir -p /usr/local/bin </dev/tty && sudo ln -sf "$BIN" /usr/local/bin/orbyte </dev/tty || \
      say "Skipped. Link it later with: sudo ln -sf \"$BIN\" /usr/local/bin/orbyte"
  fi
  say "Orbyte $("$BIN" version 2>/dev/null | head -1 | awk '{print $2}') is installed."
  [ "${ORBYTE_NO_OPEN:-}" = 1 ] || open "$DEST/Orbyte.app"
  ;;
Linux)
  case "$(uname -m)" in
    x86_64|amd64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) die "no Orbyte build for $(uname -m)" ;;
  esac
  if command -v apt-get >/dev/null 2>&1 && command -v dpkg >/dev/null 2>&1; then
    say "Downloading Orbyte for Debian/Ubuntu ($ARCH)…"
    fetch "orbyte_$ARCH.deb"
    check "orbyte_$ARCH.deb"
    say "Installing (apt asks for your password)…"
    SUDO=sudo
    [ "$(id -u)" = 0 ] && SUDO=
    $SUDO apt-get install -y "$TMP/orbyte_$ARCH.deb" </dev/tty 2>/dev/null || $SUDO apt-get install -y "$TMP/orbyte_$ARCH.deb"
    say "Orbyte is installed. Open it from your app menu, or run: orbyte app"
  else
    # The archive name carries the version; read it from the release.
    say "Finding the latest release…"
    TAG=${ORBYTE_VERSION:-$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's#.*/tag/##')}
    V=${TAG#v}
    NAME="orbyte_${V}_linux_${ARCH}.tar.gz"
    BASE="https://github.com/$REPO/releases/download/$TAG"
    fetch "$NAME"
    check "$NAME"
    tar -xzf "$TMP/$NAME" -C "$TMP"
    mkdir -p "$HOME/.local/bin"
    install -m 0755 "$TMP/orbyte_${V}_linux_${ARCH}/orbyte" "$HOME/.local/bin/orbyte"
    "$HOME/.local/bin/orbyte" install-app >/dev/null 2>&1 || true
    say "Orbyte $V is in ~/.local/bin and your app menu."
    case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) say "Add ~/.local/bin to your PATH to run orbyte from a terminal." ;; esac
  fi
  ;;
*) die "Orbyte runs on macOS and Linux" ;;
esac
