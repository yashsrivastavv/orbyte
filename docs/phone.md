# Phone and notifications

Answer agents and approve plans from your phone, and how Orbyte notifies you. Back to the [README](../README.md).

## Phone

The phone app answers agents, reviews plans and opens merges without the laptop. It is a second,
separate listener on an address of your private network; the loopback API stays as it is.

1. Put the computer and phone on the same [Tailscale](https://tailscale.com) network (best: traffic
   is encrypted and the address is reachable anywhere) or the same Wi-Fi.
2. Open Settings › Phone. It lists this computer's Tailscale and Wi-Fi addresses: press
   **Turn on and pair** next to the one your phone can reach. The phone app starts at once, with no
   restart, and a QR code appears. You can also type another address, or set `ORBYTE_REMOTE_ADDR`.
   It never listens on `0.0.0.0`.
3. Scan the QR code with the Orbyte app for iPhone or Android (below), or with the phone's camera to open the
   phone app in the browser, then add it to your home screen. The link and the code are shown too.
   **Pair a phone** shows a new code later; **Turn off** stops the listener.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="../assets/ui-phone-setup-light.png">
    <img src="../assets/ui-phone-setup.png" alt="Settings › Phone with the phone app off: this computer's Tailscale address 100.101.45.12:7734 and Wi-Fi address 192.168.29.227:7734, each with a Turn on and pair button" width="49%">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="../assets/ui-phone-pair-light.png">
    <img src="../assets/ui-phone-pair.png" alt="Settings › Phone after Turn on and pair: the phone app is on at http://100.101.45.12:7734 and a QR code, the pairing link and the code K7QM-4WZP are shown" width="49%">
  </picture>
</p>
<p align="center"><sub>Settings › Phone: pick an address and press <b>Turn on and pair</b>, then scan the QR code.</sub></p>

**Android app.** `android/` is a native Kotlin and Jetpack Compose app with the same screens: the
Inbox with Allow, Always and Deny in place, the crew, each agent's conversation with a message box,
sign-offs, plans to approve or revise, and pull requests grouped by what they need. Pair it by
scanning the same QR code. It checks in every 15 minutes in the background and notifies you of
anything new (add ntfy for instant alerts). Every release attaches **orbyte-android.apk**, signed
with one key, and the app updates itself from Settings › Updates after checking the download against
the release's SHA256SUMS. Maintainers: run `scripts/android-keystore.sh` once to create that key and
store it as GitHub secrets.

**iPhone app.** `ios/Orbyte` is a native SwiftUI app: what needs you with Allow and Deny in place,
the crew by project, each agent's conversation, plans to approve, and a Pull requests tab (ready to
merge, needs fixing, in review, merged) for every PR and MR the crew opened. It pairs by scanning that QR code, keeps
each computer's device token in the Keychain, and switches between your paired computers.
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="../assets/ui-iphone-pair-light.png">
    <img src="../assets/ui-iphone-pair.png" alt="The iPhone app's pairing screen scanning the QR code, Settings with three paired computers, and the switcher menu at the top of Needs you" width="72%">
  </picture>
</p>

Build it with Xcode and XcodeGen (`ios/Orbyte/build.sh`); see [ios/Orbyte/README.md](../ios/Orbyte/README.md).
For HTTPS, which iOS prefers, put Tailscale Serve in front: turn the phone app on at `127.0.0.1:7734`,
run `tailscale serve --bg 7734`, and set **Phone URL** (`ORBYTE_PHONE_URL`) to the
`https://<computer>.<tailnet>.ts.net` address it gives you.

Every request from the phone needs the device cookie it got when pairing; a code works once, for 10
minutes, and is spent after five wrong guesses. Settings lists paired phones and removes them. The
phone can only see what needs you and the crew, read agents' conversations, answer permission
prompts, message an agent, and approve or revise a plan; merging opens the PR on GitHub or GitLab.
On plain Wi-Fi the connection is not encrypted, so prefer Tailscale.

## Notifications

Orbyte tells you when an agent needs you (with what it wants, such as `Wants to use Bash: make
migrate-up`), when a plan is ready for review, when a PR is ready to merge or merged, and when an
agent stops by itself. Nothing is repeated, and starting the daemon never replays old news.

Orbyte stays quiet when you are already looking: while the Orbyte window (or its browser tab) is in
front, no desktop or phone notification is sent. When Core watches the crew live (Settings › Core,
`ORBYTE_CORE_LIVE=1`), an agent's question waits 45 seconds for Core to deal with it, and you are
only told if it is still waiting after that.

- **Desktop:** macOS Notification Center, or `notify-send` on Linux. On by default; Settings ›
  Notifications turns it off.
- **Phone:** through [ntfy](https://ntfy.sh). Install the ntfy app, subscribe to a topic only you
  know (anyone who knows the name can read it, so make it long and random), then add
  `export ORBYTE_NTFY_URL=https://ntfy.sh/<your-topic>` to your shell and restart Orbyte. A
  self-hosted ntfy server works too; `ORBYTE_NTFY_TOKEN` is sent for a protected topic. With the
  phone app paired (below), tapping a push opens that mission.
