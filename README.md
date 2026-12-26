# Abeam

Your Android phone on your Windows PC. Two small apps, no account, no server.

- Phone notifications on the PC, with reply and dismiss
- Photos and videos, newest first, streamed from the phone
- Files both ways
- Clipboard: what you copy on the PC goes to the phone; **Get clipboard** fetches the phone's
- Ring the phone, see its battery
- Reconnects by itself, on Wi-Fi or, if you turn it on, from anywhere

## Download

Get both from the newest version on the [releases page](https://github.com/Billkatir/abeam/releases):

1. **PC** (Windows 10 or 11): download `Abeam.exe` and run it. There is nothing to install. The file isn't code-signed, so Windows may warn you: choose **More info**, then **Run anyway**.
2. **Phone** (Android 10 or newer): download `Abeam.apk` on the phone and open it.

Then follow [First use](#first-use).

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

1. Start Abeam on the PC. If Windows asks about the firewall, allow private networks.
2. Open Abeam on the phone and allow each step it shows.
3. Click **Pair a phone** on the PC, tap **Scan QR code** on the phone.

Some phones (Xiaomi and others) close background apps. Turn on Autostart, and lock Abeam in the recent apps screen.

If Android greys out notification access after installing the APK yourself, open Abeam's App info, tap the ⋮ menu and choose **Allow restricted settings**.

## Privacy

No account and no server of ours; the developer receives nothing. Google's QR scanner component reports usage data to Google. See the [privacy policy](PRIVACY.md).

## What it runs on

- **PC:** Windows 10 or 11, 64-bit. The window uses Microsoft Edge, which comes with Windows; without it, your default browser opens instead. No Mac or Linux.
- **Phone:** Android 10 or newer. No iPhone.
- Phones without Google Play services can't scan the QR code. Pair on the same Wi-Fi with the 6 digits instead.
- Some networks, such as offices and hotels, stop devices from seeing each other or block tunnels.

## Status

Early. So far tested on one phone (Xiaomi, Android 14, HyperOS) and one PC (Windows 10). If something fails on yours, please [open an issue](https://github.com/Billkatir/abeam/issues).

## Licence

[MIT](LICENSE). Includes [cloudflared](https://github.com/cloudflare/cloudflared) (Apache 2.0), [coder/websocket](https://github.com/coder/websocket), [fyne.io/systray](https://github.com/fyne-io/systray) [rsc.io/qr](https://github.com/rsc/qr) and [go-toast](https://git.sr.ht/~jackmordaunt/go-toast), under their own licences, listed in `THIRD_PARTY_LICENSES.txt` with each release. Not affiliated with Cloudflare, Google or Microsoft.
