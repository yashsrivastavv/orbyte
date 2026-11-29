# ORBYTE for iPhone

A small native app for the ORBYTE phone app: scan the QR code in ORBYTE ›
Settings › Phone to pair, then see what needs you, answer permission prompts,
read and message agents, and approve plans. Pair with several computers and
switch between them. Device tokens are kept in the Keychain.

## Build and install

Needs a Mac with Xcode 15 or later and [XcodeGen](https://github.com/yonaskolb/XcodeGen).

```sh
brew install xcodegen
ios/ORBYTE/build.sh          # generates ORBYTE.xcodeproj and opens it
```

In Xcode, select the ORBYTE target › Signing & Capabilities › Team (your Apple
ID works; a free account's apps run for 7 days before you reinstall them),
change the bundle identifier if Xcode asks, connect your iPhone, choose it as
the destination and press Run. The first time, allow the developer on the
iPhone under Settings › General › VPN & Device Management.

## Pair

1. On the computer, turn the phone app on (Settings › Phone › Address) and
   restart ORBYTE.
2. Press **Pair a phone**: a QR code appears.
3. In the iPhone app, tap the scan button and point the camera at it.

The QR code also works with the iPhone's own Camera app: it opens the phone
app in Safari, where you can add it to the home screen instead.

## Reaching the computer

The app works over plain HTTP on your Wi-Fi or Tailscale address, but HTTPS
is better: with [Tailscale](https://tailscale.com) on both devices, set the
phone app's Address to `127.0.0.1:7734`, run

```sh
tailscale serve --bg 7734
```

on the computer, and set **Phone URL** in Settings › Phone to the
`https://<computer>.<tailnet>.ts.net` address it prints. Pair after that, so the
QR code carries the HTTPS address.
