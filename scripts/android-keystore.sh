#!/bin/sh
# Makes the key that signs Orbyte's Android app and stores it as GitHub
# secrets, so every release is signed by the same key and installs over the
# one before (Android refuses an update signed by another key).
#
# Run it once, on your own computer, with the GitHub CLI signed in:
#   scripts/android-keystore.sh
# Keep the .jks file and its password somewhere safe (a password manager):
# losing them means people must uninstall the app to get the next version.
set -eu

repo=${ORBYTE_REPO:-yashsrivastavv/orbyte}
out=${1:-"$HOME/orbyte-android.jks"}

command -v keytool >/dev/null || { echo "keytool is missing: install a JDK (brew install openjdk, or apt install default-jdk-headless)" >&2; exit 1; }
command -v gh >/dev/null || { echo "gh is missing: install the GitHub CLI and run gh auth login" >&2; exit 1; }
[ -e "$out" ] && { echo "$out already exists; pass another path, or remove it first" >&2; exit 1; }

pass=$(LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c 32)
keytool -genkeypair -v -keystore "$out" -storetype PKCS12 -alias orbyte \
  -keyalg RSA -keysize 4096 -validity 10000 \
  -storepass "$pass" -keypass "$pass" \
  -dname "CN=Orbyte, O=Orbyte, C=IN" >/dev/null 2>&1
chmod 600 "$out"

base64 < "$out" | tr -d '\n' | gh secret set ANDROID_KEYSTORE_BASE64 --repo "$repo"
printf '%s' "$pass" | gh secret set ANDROID_KEYSTORE_PASSWORD --repo "$repo"
printf '%s' orbyte | gh secret set ANDROID_KEY_ALIAS --repo "$repo"
printf '%s' "$pass" | gh secret set ANDROID_KEY_PASSWORD --repo "$repo"

echo "Signing key: $out"
echo "Password:    $pass"
echo
echo "Saved as GitHub secrets on $repo. Store the file and the password in your password manager;"
echo "the next release (Actions › Release) signs orbyte-android.apk with this key."
