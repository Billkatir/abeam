# Play Store listing

**Name:** Abeam: phone on your PC

**Short description:** Notifications, photos, files and clipboard on your Windows PC. No account.

**Category:** Tools. **Free**, no ads, no purchases.

**Privacy policy:** https://github.com/Billkatir/abeam/blob/main/PRIVACY.md

**Pictures:** `icon.png` (512x512), `feature.png` (1024x500), `screenshot-1.png` and `screenshot-2.png` (1080x1920, example data).

## Full description

Abeam puts your phone on your Windows PC. It needs the free Abeam app for Windows: https://github.com/Billkatir/abeam/releases

- See phone notifications on the PC, reply and dismiss
- Browse your phone's photos and videos, newest first
- Send files both ways
- Copy on the PC, paste on the phone, and fetch the phone's clipboard with one click
- Ring your phone when you can't find it

Pair once by scanning a QR code. After that it connects by itself on your Wi-Fi. Turn on "Connect away from home" to use it from other networks too.

No account and no server of ours: your phone talks to your own PC, encrypted. Open source.

## Permission declarations

**Photos and videos (READ_MEDIA_IMAGES, READ_MEDIA_VIDEO).** Browsing the whole phone gallery from the PC, newest first, is a core feature. The user is at the PC, not holding the phone, and new pictures must appear as they are taken, so the photo picker, which needs a selection on the phone each time, cannot do this. If access is refused, everything else still works.

**Notification access.** Shows the phone's notifications on the user's own paired PC, where they can reply and dismiss.

**Display over other apps.** Android only lets a focused app use the clipboard. Abeam opens an invisible 1-pixel window for a moment when the user clicks Get clipboard on the PC or copies text there.

**Ignore battery optimisation.** Keeps the connection to the paired PC alive while the screen is off.

## Data safety form: facts to answer from

- The developer receives nothing. Notifications, photos, videos, files and clipboard go only to the user's own PC, encrypted end to end between the two devices.
- Google's ML Kit scanner sends Google device or other identifiers, app info, and diagnostics and performance data, for diagnostics and analytics, encrypted in transit. This has to be declared. Check https://developers.google.com/ml-kit/android-data-disclosure when filling in the form.
