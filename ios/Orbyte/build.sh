#!/bin/sh
# Generates Orbyte.xcodeproj and opens it in Xcode. Needs Xcode 15+ and
# XcodeGen (brew install xcodegen). In Xcode: pick your team under
# Signing & Capabilities, connect your iPhone, and press Run.
set -eu
cd "$(dirname "$0")"
if ! command -v xcodegen >/dev/null 2>&1; then
  echo "XcodeGen is needed: brew install xcodegen" >&2
  exit 1
fi
xcodegen generate
open Orbyte.xcodeproj
