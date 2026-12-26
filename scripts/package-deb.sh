#!/bin/sh
# Builds Debian/Ubuntu packages of Orbyte into dist/: orbyte_amd64.deb and
# orbyte_arm64.deb. Each installs /usr/bin/orbyte, the app's menu entry and
# its icons; the menu entry opens the Orbyte window (orbyte app).
# Needs Go, dpkg-deb and ImageMagick (convert).
# Usage: scripts/package-deb.sh v0.3.1 [amd64 arm64]
set -eu
VERSION=${1:?usage: scripts/package-deb.sh vX.Y.Z [arch...]}
shift
ARCHES=${*:-amd64 arm64}
V=${VERSION#v}
cd "$(dirname "$0")/.."
mkdir -p dist

for arch in $ARCHES; do
  root=$(mktemp -d)
  chmod 0755 "$root"
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/yashsrivastavv/orbyte/internal/daemon.Version=$V" \
    -o "$root/usr/bin/orbyte" ./cmd/orbyte

  mkdir -p "$root/usr/share/applications" "$root/usr/share/doc/orbyte" "$root/usr/share/icons/hicolor/scalable/apps" "$root/usr/lib/orbyte"
  install -m 0755 desktop/linux/orbyte-window "$root/usr/lib/orbyte/orbyte-window"
  # Named after the window's application id, so GNOME (Wayland) shows the
  # right icon in the Dock.
  cat > "$root/usr/share/applications/dev.getorbyte.Orbyte.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=Orbyte
GenericName=Agent orchestrator
Comment=A local crew of Claude Code agents, from Jira ticket to tested pull request
Exec=/usr/bin/orbyte app
Icon=orbyte
Terminal=false
Categories=Development;
Keywords=claude;agents;jira;pull request;
StartupWMClass=Orbyte
StartupNotify=true
EOF
  cp assets/logo.svg "$root/usr/share/icons/hicolor/scalable/apps/orbyte.svg"
  for s in 48 64 128 256 512; do
    mkdir -p "$root/usr/share/icons/hicolor/${s}x${s}/apps"
    convert assets/logo.png -resize "${s}x${s}" "$root/usr/share/icons/hicolor/${s}x${s}/apps/orbyte.png"
  done
  cp LICENSE "$root/usr/share/doc/orbyte/copyright"

  mkdir -p "$root/DEBIAN"
  size=$(du -sk "$root/usr" | cut -f1)
  cat > "$root/DEBIAN/control" <<EOF
Package: orbyte
Version: $V
Architecture: $arch
Maintainer: Yash Srivastava <noreply@getorbyte.dev>
Installed-Size: $size
Depends: tmux, git, python3-gi, gir1.2-gtk-3.0, gir1.2-webkit2-4.1 | gir1.2-webkit2-4.0
Recommends: libsecret-tools, gir1.2-ayatanaappindicator3-0.1
Suggests: gh, glab
Section: devel
Priority: optional
Homepage: https://getorbyte.dev
Description: Local crew of Claude Code agents, from Jira ticket to tested PR
 Orbyte runs named Claude Code agents (Dev, QA, Review) on your machine,
 each in its own git worktree, and takes a Jira ticket to a tested pull or
 merge request while you approve from the desktop app or your phone.
 Agents use your own Claude Code subscription; install Claude Code first.
EOF
  # Refresh the menu and icon caches where the tools exist.
  cat > "$root/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q /usr/share/applications || true
command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q -t /usr/share/icons/hicolor || true
exit 0
EOF
  cp "$root/DEBIAN/postinst" "$root/DEBIAN/postrm"
  chmod 0755 "$root/DEBIAN/postinst" "$root/DEBIAN/postrm" "$root/usr/bin/orbyte"
  find "$root/usr" -type d -exec chmod 0755 {} +
  find "$root/usr/share" -type f -exec chmod 0644 {} +
  chmod 0755 "$root/usr/lib/orbyte/orbyte-window"

  dpkg-deb --root-owner-group --build "$root" "dist/orbyte_${arch}.deb" >/dev/null
  rm -rf "$root"
  echo "Built dist/orbyte_${arch}.deb"
done
