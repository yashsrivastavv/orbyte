#!/bin/sh
# Writes Orbyte's winget files (Microsoft's `winget install`) for a published
# release to dist/winget. With --submit it also opens the pull request on
# microsoft/winget-pkgs from your own GitHub account, with gh; that is public,
# so it shows what it will send and asks first. Works on macOS and Linux.
# Usage: scripts/winget.sh v1.1.4 [--submit]
set -eu
VERSION=${1:?usage: scripts/winget.sh vX.Y.Z [--submit]}
V=${VERSION#v}
case "$V" in *[!0-9.]*|"") echo "not a release version: $VERSION" >&2; exit 1 ;; esac
cd "$(dirname "$0")/.."
ID=yashsrivastavv.Orbyte
REPO=https://github.com/yashsrivastavv/orbyte
URL=$REPO/releases/download/v$V/Orbyte-Setup.exe
SUM=$(curl -fsSL "$REPO/releases/download/v$V/SHA256SUMS" | awk '$2 == "Orbyte-Setup.exe" { print toupper($1) }')
[ ${#SUM} = 64 ] || { echo "release v$V has no Orbyte-Setup.exe checksum" >&2; exit 1; }
REL=manifests/y/yashsrivastavv/Orbyte/$V
OUT=dist/winget/$REL
rm -rf dist/winget
mkdir -p "$OUT"
S=1.12.0
head_() { printf '# yaml-language-server: $schema=https://aka.ms/winget-manifest.%s.%s.schema.json\n\nPackageIdentifier: %s\nPackageVersion: %s\n' "$1" "$S" "$ID" "$V"; }
{ head_ version; cat <<Y
DefaultLocale: en-US
ManifestType: version
ManifestVersion: $S
Y
} > "$OUT/$ID.yaml"
{ head_ installer; cat <<Y
MinimumOSVersion: 10.0.17763.0
InstallerType: nullsoft
Scope: user
InstallModes:
- interactive
- silent
UpgradeBehavior: install
ProductCode: Orbyte
Installers:
- Architecture: x64
  InstallerUrl: $URL
  InstallerSha256: $SUM
ManifestType: installer
ManifestVersion: $S
Y
} > "$OUT/$ID.installer.yaml"
{ head_ defaultLocale; cat <<Y
PackageLocale: en-US
Publisher: Yash Srivastava
PublisherUrl: https://github.com/yashsrivastavv
PublisherSupportUrl: $REPO/issues
PackageName: Orbyte
PackageUrl: https://getorbyte.dev
License: Apache-2.0
LicenseUrl: $REPO/blob/main/LICENSE
PrivacyUrl: $REPO#what-leaves-your-machine
ShortDescription: A local crew of coding agents that takes a ticket to a tested pull request, with your approval at each step.
Description: |-
  Orbyte runs a small crew of coding agents on your own computer. A Dev agent makes the change, QA tests it and Review reads it, each in its own Git worktree, and you approve the work before it moves on.
  Agents run in WSL, or on Windows itself (beta). Needs Claude Code, and Git for Windows when agents run on Windows itself.
Moniker: orbyte
Tags:
- ai
- claude-code
- coding-agent
- developer-tools
- git
ReleaseNotesUrl: $REPO/releases/tag/v$V
ManifestType: defaultLocale
ManifestVersion: $S
Y
} > "$OUT/$ID.locale.en-US.yaml"
ls "$OUT"
[ "${2:-}" = --submit ] || exit 0

command -v gh >/dev/null 2>&1 || { echo "install the GitHub CLI first: brew install gh, then gh auth login" >&2; exit 1; }
UP=microsoft/winget-pkgs
ME=$(gh api user -q .login)
if gh api "repos/$UP/contents/manifests/y/yashsrivastavv/Orbyte" >/dev/null 2>&1; then
  TITLE="New version: $ID version $V"
else
  TITLE="New package: $ID version $V"
fi
echo
echo "This opens a public pull request on $UP as $ME:"
echo "  $TITLE"
printf 'Open it? [y/N] '
read -r yes </dev/tty
case "$yes" in y|Y|yes) ;; *) echo "Nothing was sent."; exit 0 ;; esac
gh repo fork "$UP" --clone=false >/dev/null 2>&1 || true
FORK=$ME/winget-pkgs
i=0
until gh api "repos/$FORK" >/dev/null 2>&1; do
  i=$((i + 1)); [ $i -lt 30 ] || { echo "your fork $FORK did not appear" >&2; exit 1; }
  sleep 2
done
BRANCH=orbyte-$V
BASE=$(gh api "repos/$UP/git/ref/heads/master" -q .object.sha)
gh api "repos/$FORK/git/refs" -f ref="refs/heads/$BRANCH" -f sha="$BASE" >/dev/null || {
  echo "GitHub did not accept the branch. If it mentions the workflow scope, run: gh auth refresh -s workflow" >&2; exit 1; }
for f in "$OUT"/*.yaml; do
  gh api -X PUT "repos/$FORK/contents/$REL/$(basename "$f")" -f message="$TITLE" -f branch="$BRANCH" \
    -f content="$(base64 < "$f" | tr -d '\n')" >/dev/null
done
gh pr create --repo "$UP" --base master --head "$ME:$BRANCH" --title "$TITLE" --body "Orbyte $V, from its GitHub release.

The manifests pass \`winget validate\` (winget 1.11 only notes that it predates schema 1.12), and the installer they name was installed silently and uninstalled on Windows in CI: $REPO/actions/workflows/winget.yml"
