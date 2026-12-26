# Abeam

Your Android phone on your Windows PC. Two small apps, no account, no server.

- Phone notifications on the PC, with reply and dismiss
- Photos and videos, newest first, streamed from the phone
- Files both ways
- Clipboard: what you copy on the PC goes to the phone; **Get clipboard** fetches the phone's
- Ring the phone, see its battery
- Reconnects by itself, on Wi-Fi or, if you turn it on, from anywhere

## How it works

`pc/` is one Go program that sits in the tray. `android/` is a small Kotlin app without UI libraries. Its connection lives in Android's notification listener, which the system keeps running, so there is no permanent notification.

**At home** the phone connects straight to the PC over TLS. It pins the PC's certificate when pairing.

**Pairing** is by QR code, on any network. The code carries the PC's fingerprint and a key that works once, for five minutes. Without a camera, pick the PC on the same Wi-Fi and compare 6 digits.

**Away from home** (off by default) the PC opens its own free Cloudflare quick tunnel; the code for that is built in. The same pinned TLS runs inside the tunnel, so Cloudflare only carries encrypted data. The tunnel's address changes, so the PC also leaves it on [ntfy.sh](https://ntfy.sh), encrypted with the pairing secret. Over the internet, pairing is only possible with the QR code; the tunnel also runs while the PC shows one. Quick tunnels have no uptime guarantee and are subject to Cloudflare's terms.

## Build

PC, on Windows with Go:

    cd pc
    go test .
    go build -trimpath -ldflags "-s -w -H windowsgui" -o abeam.exe .

Phone, with JDK 17 or newer and the Android SDK (set `ANDROID_HOME` or `android/local.properties`):

    cd android
    ./gradlew assembleDebug

## First use

1. Start `abeam.exe`. If Windows asks about the firewall, allow private networks.
2. Open Abeam on the phone and allow each step it shows.
3. Click **Pair a phone** on the PC, tap **Scan QR code** on the phone.

Some phones (Xiaomi and others) close background apps. Turn on Autostart, and lock Abeam in the recent apps screen.

## Status

Early. Tested on one phone (Android 14, HyperOS) and Windows 10.

## Third-party code

Includes [cloudflared](https://github.com/cloudflare/cloudflared) (Apache 2.0), [coder/websocket](https://github.com/coder/websocket), [fyne.io/systray](https://github.com/fyne-io/systray) [rsc.io/qr](https://github.com/rsc/qr) and [go-toast](https://git.sr.ht/~jackmordaunt/go-toast), under their own licences. Not affiliated with Cloudflare, Google or Microsoft.
