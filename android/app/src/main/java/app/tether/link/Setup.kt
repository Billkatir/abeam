package app.tether.link

import android.app.AppOpsManager
import android.app.NotificationManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.PowerManager
import android.os.Process
import android.provider.Settings

/**
 * One thing the phone must allow. [isOn] asks the system, never our own memory;
 * null means this phone won't tell us, so the user has to confirm it.
 */
class Step(
    val id: String, val title: String, val why: String, val button: String, val stillOff: String,
    val optional: Boolean = false, val permissions: List<String> = emptyList(), val open: List<Intent>, val isOn: () -> Boolean?,
)

private val xiaomi = Build.MANUFACTURER.equals("xiaomi", true)

fun setupSteps(c: Context): List<Step> {
    val me = ComponentName(c, LinkService::class.java)
    val self = Uri.parse("package:${c.packageName}")
    val list = mutableListOf(
        Step(
            "notifications", "Notification access",
            "Shows this phone's notifications on your PC, and lets you reply from there. They include message text, and go encrypted over your Wi-Fi only to the PC you pair. Nothing goes to a server.",
            "Allow", "Still off. Find Abeam in the list and turn it on. If the switch is greyed out, open Abeam's App info, tap the ⋮ menu and choose Allow restricted settings.",
            open = listOfNotNull(
                if (Build.VERSION.SDK_INT >= 30) Intent(Settings.ACTION_NOTIFICATION_LISTENER_DETAIL_SETTINGS)
                    .putExtra(Settings.EXTRA_NOTIFICATION_LISTENER_COMPONENT_NAME, me.flattenToString()) else null,
                Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS)),
        ) { c.getSystemService(NotificationManager::class.java).isNotificationListenerAccessGranted(me) },
        Step(
            "battery", "Stay on in the background",
            "Keeps the connection up while the screen is off.",
            "Allow", "Still off. Tap Allow again and accept.",
            open = listOf(Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, self), Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)),
        ) { c.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(c.packageName) },
    )
    if (xiaomi) list += Step(
        "autostart", "Autostart",
        "Xiaomi phones close apps and don't let them come back. This lets Abeam restart by itself.",
        "Open Autostart", "Still off. Find Abeam near the top of the list and turn it on.",
        open = listOf(
            Intent().setClassName("com.miui.securitycenter", "com.miui.permcenter.autostart.AutoStartManagementActivity"),
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, self)),
    ) { autostartOn(c) }
    list += Step(
        "photos", "Photos and videos",
        "Shows this phone's photos and videos in the Photos tab on your PC. They are sent only when you open that tab, straight to your PC.",
        "Allow", "Not all photos and videos are allowed yet. Open Permissions, then Photos and videos, and choose Allow all.",
        optional = true, permissions = photoPermissions,
        open = listOf(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, self)),
    ) { allPhotos(c) }
    list += Step(
        "filealerts", "Tell you when a file arrives",
        "Shows a notification when your PC sends a file. Tap it to see the file in its folder.",
        "Allow", "Still off. Tap Allow and turn on notifications for Abeam.",
        optional = true,
        permissions = if (Build.VERSION.SDK_INT >= 33) listOf(android.Manifest.permission.POST_NOTIFICATIONS) else emptyList(),
        open = listOf(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, c.packageName)),
    ) { c.getSystemService(NotificationManager::class.java).areNotificationsEnabled() }
    list += Step(
        "overlay", "Display over other apps",
        "Lets the Get clipboard button on your PC read what you copied here. Abeam shows nothing on top of your apps.",
        "Allow", "Still off. Find Abeam and turn it on. You can skip this if you don't need the clipboard.",
        optional = true,
        open = listOf(Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION, self), Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION)),
    ) { Settings.canDrawOverlays(c) }
    if (xiaomi) list += Step(
        "clipboard", "Clipboard",
        "Lets the clipboard work between phone and PC while Abeam is closed.",
        "Open permissions", "Still off. Look for the clipboard permission and choose Always allow. If your phone doesn't list it, skip this.",
        optional = true,
        open = listOf(
            Intent("miui.intent.action.APP_PERM_EDITOR").setPackage("com.miui.securitycenter").putExtra("extra_pkgname", c.packageName),
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, self)),
    ) { !clipboardLimited(c) }
    return list
}

/** HyperOS and MIUI keep this switch in a private app-op, readable only by number. */
private fun autostartOn(c: Context): Boolean? = try {
    val m = AppOpsManager::class.java.getMethod("checkOpNoThrow", Int::class.java, Int::class.java, String::class.java)
    m.invoke(c.getSystemService(AppOpsManager::class.java), 10008, Process.myUid(), c.packageName) == AppOpsManager.MODE_ALLOWED
} catch (_: Exception) { null }

/** Whether a copy would work at this moment, with the app possibly closed. */
@Suppress("DEPRECATION")
fun clipboardWritableNow(c: Context): Boolean = try {
    c.getSystemService(AppOpsManager::class.java)
        .unsafeCheckOpNoThrow("android:write_clipboard", Process.myUid(), c.packageName) != AppOpsManager.MODE_IGNORED
} catch (_: Exception) { true }

@Suppress("DEPRECATION")
fun clipboardLimited(c: Context): Boolean = try {
    c.getSystemService(AppOpsManager::class.java)
        .unsafeCheckOpRawNoThrow("android:write_clipboard", Process.myUid(), c.packageName) !in
        setOf(AppOpsManager.MODE_ALLOWED, AppOpsManager.MODE_DEFAULT)
} catch (_: Exception) { false }
