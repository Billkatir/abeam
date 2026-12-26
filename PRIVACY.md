# Abeam privacy policy

Last updated: 26 December 2026

Abeam connects your Android phone to your own Windows PC. There is no Abeam account and no Abeam server. The developer receives no data from the apps, and there are no ads. The phone app includes one Google component, the QR scanner, which reports usage data to Google (see Other services).

## What the phone app uses, and why

All of this goes only to the PC you paired, encrypted between the two devices.

- **Notifications** (title, text, app name and icon): to show them on your PC and let you reply or dismiss them.
- **Photos and videos**: to show them in the Photos tab. They are sent only while you look at them or save them on the PC.
- **Clipboard**: read only when you click Get clipboard on the PC. Text you copy on the PC is sent to the phone unless you turn that off.
- **Files**: only those you choose to send.
- **Battery level and phone model**: shown on the PC.

## What is stored

- On the phone: the pairing key and the PC's name and address. Files you receive are saved in Downloads.
- On the PC: the pairing key, the phone's name and app icons. The app window (Microsoft Edge) keeps small photo previews in its cache. Files you save go to Downloads.

Unpairing removes the phone's pairing key. Uninstalling removes the rest of the phone app's data.

## Other services

- **Connect away from home** is off unless you turn it on, or pair by QR code from another network. The PC then opens a tunnel through **Cloudflare**, which carries encrypted data and can see IP addresses and the amount of traffic, but not the content. The tunnel also runs while the PC shows a pairing code. If the phone's network can't look up the tunnel's address, the phone asks Cloudflare's DNS service. The tunnel's address is left on **ntfy.sh**, encrypted so only your phone can read it, for about 12 hours at a time. ntfy.sh can see IP addresses.
- **QR scanning** uses Google's ML Kit scanner in **Google Play services**. The picture is processed on the phone. ML Kit sends Google device information (such as manufacturer, model and Android version), app information, identifiers, and performance and usage data, for diagnostics and usage analytics. See [Google's description](https://developers.google.com/ml-kit/android-data-disclosure) and [privacy policy](https://policies.google.com/privacy).

## Children

Abeam is not directed at children.

## Contact

Questions or requests: open an issue at https://github.com/Billkatir/abeam/issues
