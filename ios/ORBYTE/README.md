# ORBYTE for iPhone

A native SwiftUI app for your ORBYTE crew. Pair it by scanning the QR code in
ORBYTE › Settings › Phone, then:

- **Needs you**: answer permission prompts in place (Allow, Always, Deny),
  reply to questions, review plans and open PRs that are ready to merge.
- **Crew**: Core, then every running agent grouped by project, each project
  with what its agents are doing now (need you, to merge, CI failed, working).
- **PRs**: every pull and merge request the crew opened, filtered by project
  and Open / Merged / All, grouped into Ready to merge, Needs fixing, In
  review, Merged and Closed. Tap one to open it and merge; swipe for the
  agent's conversation.
- **Agent**: the whole conversation, tool calls you can expand, a box to
  message the agent, and a bar to answer its permission prompt.
- **Plan**: Core's summary and tasks; approve and start, or ask for changes.
- **Settings**: pair several computers and switch between them.

Device tokens stay in the Keychain. Background App Refresh checks your
computers now and then and notifies you about anything new; for instant
alerts, also set up ntfy (see the main README).

Try it without a computer: run it with the launch argument `-demo`
(Product › Scheme › Edit Scheme › Arguments).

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

1. On the computer, open Settings › Phone and press **Turn on and pair**
   next to an address your iPhone can reach: a QR code appears.
2. In the iPhone app, tap **Scan the pairing code** and point the camera at it.

The QR code also works with the iPhone's own Camera app: it opens the phone
app in Safari, where you can add it to the home screen instead.

## Reaching the computer

The app works over plain HTTP on your Wi-Fi or Tailscale address, but HTTPS
is better: with [Tailscale](https://tailscale.com) on both devices, turn the
phone app on at `127.0.0.1:7734` (type it as another address), run

```sh
tailscale serve --bg 7734
```

on the computer, and set **Phone URL** in Settings › Phone to the
`https://<computer>.<tailnet>.ts.net` address it prints. Pair after that, so the
QR code carries the HTTPS address.

## Screenshots and the demo video

`.github/workflows/media.yml` (run it from the Actions tab) builds the app,
takes full-size iPhone screenshots of the demo in dark and light, records a
short demo (a permission request arrives, it's allowed, a plan is approved)
with the UI test in `UITests/`, trims it with `tools/trim_recording.py`, and
pushes everything to the `media` branch.
