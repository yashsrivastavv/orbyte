#!/bin/sh
# CI: pairs the debug Android app in an emulator with a real Orbyte daemon
# and takes screenshots. Needs: the daemon on 127.0.0.1:7734 (phone app) and
# $PAIR_LINK, a fresh pairing link. Run inside the emulator runner.
set -eux
APK=android/app/build/outputs/apk/debug/app-debug.apk
PKG=dev.getorbyte.orbyte.debug
mkdir -p shots
adb install -r "$APK"
adb reverse tcp:7734 tcp:7734
adb shell pm grant "$PKG" android.permission.POST_NOTIFICATIONS || true
adb shell settings put global window_animation_scale 0
adb shell settings put global transition_animation_scale 0
adb shell cmd uimode night yes

# The first screen, before pairing.
adb shell am start -W -n "$PKG/dev.getorbyte.orbyte.MainActivity"
sleep 4
adb exec-out screencap -p > shots/0-pair.png

# Pair through the deep link the QR code would give.
enc=$(python3 -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=""))' "$PAIR_LINK")
adb shell am start -W -a android.intent.action.VIEW -d "orbyte://pair?url=$enc" "$PKG"
sleep 8
adb exec-out screencap -p > shots/1-inbox.png

size=$(adb shell wm size | awk '{print $3}' | tail -1)
w=${size%x*}; h=${size#*x}
tab() { adb shell input tap $(( w * (2 * $1 + 1) / 8 )) $(( h - 120 )); sleep 3; }
tab 1; adb exec-out screencap -p > shots/2-crew.png
adb shell input tap $(( w / 2 )) $(( h * 22 / 100 )); sleep 5
adb exec-out screencap -p > shots/3-agent.png
adb shell input keyevent KEYCODE_BACK; sleep 2
tab 2; sleep 3; adb exec-out screencap -p > shots/4-prs.png
tab 3; adb exec-out screencap -p > shots/5-settings.png
adb shell cmd uimode night no; sleep 4
tab 0; sleep 3; adb exec-out screencap -p > shots/6-inbox-light.png

# The app must still be running (no crash on the way).
adb shell pidof "$PKG"
adb logcat -d -s AndroidRuntime:E | tail -40
