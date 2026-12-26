package app.tether.link

import android.app.KeyguardManager
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.RemoteInput
import android.content.BroadcastReceiver
import android.content.ClipData
import android.content.ClipboardManager
import android.content.ComponentName
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.database.ContentObserver
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.PixelFormat
import android.media.AudioAttributes
import android.media.AudioManager
import android.media.Ringtone
import android.media.RingtoneManager
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.Uri
import android.os.BatteryManager
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.provider.Settings
import android.service.notification.NotificationListenerService
import android.service.notification.StatusBarNotification
import android.util.Base64
import android.util.Log
import android.view.View
import android.view.WindowManager
import android.widget.Toast
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.EOFException
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.Executors
import java.util.concurrent.RejectedExecutionException

/**
 * The whole phone side. Android itself keeps a notification listener bound and
 * restarts it if it dies, so the connection lives here and needs no
 * foreground service, no permanent notification and no extra permission.
 */
class LinkService : NotificationListenerService() {
    companion object {
        @Volatile var instance: LinkService? = null
        @Volatile var connected = false
            private set
        @Volatile var remote = false
            private set
        @Volatile var onChange: (() -> Unit)? = null
        private const val TAG = "Abeam"
        private const val DEAD_AFTER = 75_000
    }

    private val main = Handler(Looper.getMainLooper())
    private val out = Executors.newSingleThreadExecutor()
    private val files = Executors.newSingleThreadExecutor()
    private val lock = Object()
    private lateinit var prefs: Prefs
    private lateinit var cm: ConnectivityManager
    @Volatile private var running = false
    @Volatile private var conn: Conn? = null
    @Volatile var network: Network? = null
        private set
    @Volatile var internet: Network? = null
        private set
    private var lastMailbox = 0L
    private var lastLook = 0L
    private var kicked = false
    private var fileCount = (System.currentTimeMillis() / 1000).toInt() // used on [files] only; new after a restart
    private var pendingClip: String? = null // main thread only
    private var lastBattery = -1 to false
    private val iconsSent = HashSet<String>() // used on [out] only
    private var ringtone: Ringtone? = null
    private var oldVolume = -1

    private val netCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(n: Network) { network = n; conn?.close(); kick() }
        override fun onLost(n: Network) { if (network == n) { network = null; if (!remote) conn?.close() } }
    }

    /** Whatever Android uses for the internet now: Wi-Fi or mobile data. */
    private val internetCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(n: Network) {
            val changed = internet != null && internet != n
            internet = n
            if (changed && remote) conn?.close()
            if (!connected) kick()
        }
        override fun onLost(n: Network) { if (internet == n) { internet = null; if (remote) conn?.close() } }
    }

    private val receiver = object : BroadcastReceiver() {
        override fun onReceive(c: Context, i: Intent) {
            if (i.action == Intent.ACTION_BATTERY_CHANGED) battery(i, false) else kick()
        }
    }

    override fun onCreate() {
        super.onCreate()
        prefs = Prefs(this)
        cm = getSystemService(ConnectivityManager::class.java)
        running = true
        instance = this
        val req = NetworkRequest.Builder().removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .addTransportType(NetworkCapabilities.TRANSPORT_WIFI).build()
        cm.registerNetworkCallback(req, netCallback)
        cm.registerDefaultNetworkCallback(internetCallback)
        registerReceiver(receiver, IntentFilter(Intent.ACTION_BATTERY_CHANGED).apply { addAction(Intent.ACTION_SCREEN_ON) })
        contentResolver.registerContentObserver(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, true, photoObserver)
        contentResolver.registerContentObserver(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, true, photoObserver)
        Thread(::loop, "link").start()
        onChange?.invoke()
    }

    override fun onDestroy() {
        running = false
        instance = null
        cm.unregisterNetworkCallback(netCallback)
        cm.unregisterNetworkCallback(internetCallback)
        unregisterReceiver(receiver)
        contentResolver.unregisterContentObserver(photoObserver)
        main.removeCallbacks(tellPhotos)
        conn?.close()
        kick()
        ring(false)
        out.shutdown()
        files.shutdown()
        super.onDestroy()
    }

    override fun onListenerDisconnected() = requestRebind(ComponentName(this, LinkService::class.java))

    // --- connection ---

    /** Try again right now: the network came back, the screen went on, or pairing changed. */
    fun kick() = synchronized(lock) { kicked = true; lock.notifyAll() }

    fun restart() { conn?.close(); kick() }

    /** Forgets the PC, and tells it if it is connected. */
    fun unpair() {
        val c = conn
        prefs.forget()
        try { out.execute { if (connected) try { c?.send(msg("unpaired")) } catch (_: IOException) {}; restart() } } catch (_: RejectedExecutionException) {}
    }

    private fun pause(ms: Long) = synchronized(lock) {
        if (!kicked) lock.wait(ms) // 0 waits until kicked
        kicked = false
    }

    private fun loop() {
        var wait = 1000L
        while (running) {
            val pc = prefs.pc
            if (pc == null || network == null && internet == null) { pause(0); continue }
            try {
                connect(pc).use {
                    conn = it
                    it.send(msg("hello", "id" to prefs.id, "secret" to prefs.secret))
                    if (it.read().getString("t") != "ok") {
                        Log.w(TAG, "PC no longer knows this phone")
                        prefs.forget()
                        onChange?.invoke()
                        return@use
                    }
                    wait = 1000L
                    it.timeout(DEAD_AFTER)
                    connected = true
                    onChange?.invoke()
                    Log.i(TAG, if (remote) "connected over the internet" else "connected")
                    greet()
                    while (true) handle(it.read())
                }
            } catch (e: Exception) {
                if (running) Log.i(TAG, "link down: $e")
            } finally {
                conn = null
                if (connected) { connected = false; lostAt = SystemClock.elapsedRealtime(); onChange?.invoke() }
            }
            if (!running) break
            pause(wait)
            wait = (wait * 2).coerceAtMost(if (eager()) 8_000 else if (network != null) 60_000 else 300_000)
        }
    }

    @Volatile private var lostAt = 0L

    /** Just lost, or the app is open: a restarted PC needs some seconds to leave its new address, so look often for a while. */
    private fun eager() = onChange != null || lostAt != 0L && SystemClock.elapsedRealtime() - lostAt < 180_000

    /** Directly over Wi-Fi if possible, otherwise through the PC's tunnel. */
    private fun connect(pc: Pc): Conn {
        var problem: Exception = IOException("no network")
        network?.let { net ->
            try {
                val c = try {
                    connectHere(net, pc)
                } catch (e: IOException) {
                    // The PC may have a new address.
                    val now = discover(net, addresses(net), pc.id).firstOrNull() ?: throw e
                    prefs.moved(now)
                    connectHere(net, now)
                }
                if (network != net) { c.close(); throw IOException("network changed") }
                remote = false
                return c
            } catch (e: Exception) { problem = e }
        }
        val out = internet
        if (!prefs.awayOn || out == null) throw problem
        if (prefs.away.isNotEmpty()) try { return away(out, pc) } catch (e: Exception) { problem = e }
        // The tunnel's address changes when the PC restarts; it leaves the new one for us.
        val t = SystemClock.elapsedRealtime()
        if (lastMailbox == 0L || t - lastMailbox > if (eager()) 6_000 else 120_000) {
            lastMailbox = t
            val n = readMailbox(out, prefs.secret ?: throw problem)
            if (n != null && n.time > prefs.awayTime && n.url != prefs.away) {
                Log.i(TAG, "new address from the mailbox")
                prefs.saveAway(n.url, n.time)
                return away(out, pc)
            }
        }
        throw problem
    }

    private fun away(net: Network, pc: Pc): Conn {
        val c = Conn(tunnelSocket(net, prefs.away), pc)
        remote = true
        return c
    }

    /** Now and then, look whether the direct way works again. */
    private fun lookHome() {
        val net = network ?: return
        val pc = prefs.pc ?: return
        val t = SystemClock.elapsedRealtime()
        if (!remote || t - lastLook < 300_000) return
        lastLook = t
        Thread {
            try { if (discover(net, addresses(net), pc.id).isNotEmpty() && remote) restart() } catch (_: Exception) {}
        }.start()
    }

    fun addresses(n: Network) = cm.getLinkProperties(n)?.linkAddresses?.map { it.address } ?: emptyList()

    fun send(o: JSONObject): Boolean {
        val c = conn ?: return false
        if (!connected) return false
        return try {
            out.execute { try { c.send(o) } catch (e: IOException) { c.close() } }
            true
        } catch (_: RejectedExecutionException) { false }
    }

    private fun greet() {
        out.execute { iconsSent.clear() }
        registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))?.let { battery(it, true) }
        // Not bound yet is fine: onListenerConnected sends them then.
        try { activeNotifications?.forEach { post(it, true) } } catch (e: RuntimeException) { Log.i(TAG, "no list yet: $e") }
    }

    private fun handle(m: JSONObject) {
        val key = m.optString("key")
        when (m.getString("t")) {
            "ping" -> { send(msg("pong")); lookHome() }
            "unpaired" -> {
                Log.i(TAG, "unpaired by the PC")
                prefs.forget()
                conn?.close()
                onChange?.invoke()
            }
            "away" -> {
                val url = m.optString("data")
                prefs.setAwayOn(url.isNotEmpty())
                prefs.saveAway(url, m.optLong("time"))
            }
            "dismiss" -> cancelNotification(key)
            "reply" -> reply(key, m.optString("text"))
            "ring" -> main.post { ring(m.optBoolean("on")) }
            "clip" -> main.post { gotClip(m.optString("text"), m.optBoolean("quiet")) }
            "getclip" -> main.post(::giveClip)
            "info" -> toast(m.optString("text"))
            "getmedia" -> Thread(::media, "media").start()
            "offer" -> files.execute { fetch(key) }
        }
    }

    private fun battery(i: Intent, force: Boolean) {
        val scale = i.getIntExtra(BatteryManager.EXTRA_SCALE, 100).coerceAtLeast(1)
        val now = i.getIntExtra(BatteryManager.EXTRA_LEVEL, 0) * 100 / scale to (i.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) != 0)
        if (force || now != lastBattery) {
            lastBattery = now
            send(msg("status", "bat" to now.first, "on" to now.second))
        }
    }

    // --- notifications ---

    override fun onListenerConnected() {
        instance = this
        if (connected) greet()
    }

    override fun onNotificationPosted(n: StatusBarNotification) = post(n, false)
    override fun onNotificationRemoved(n: StatusBarNotification) { send(msg("gone", "key" to n.key)) }

    private fun post(s: StatusBarNotification, old: Boolean) {
        if (!connected) return
        val n = s.notification
        val hidden = Notification.FLAG_ONGOING_EVENT or Notification.FLAG_GROUP_SUMMARY or
            Notification.FLAG_FOREGROUND_SERVICE or Notification.FLAG_LOCAL_ONLY
        if (n.flags and hidden != 0 || s.packageName == packageName) return
        val title = n.extras.getCharSequence(Notification.EXTRA_TITLE)?.toString().orEmpty()
        val text = (n.extras.getCharSequence(Notification.EXTRA_BIG_TEXT) ?: n.extras.getCharSequence(Notification.EXTRA_TEXT))?.toString().orEmpty()
        if (title.isBlank() && text.isBlank()) return
        val rank = Ranking()
        val silent = currentRanking?.getRanking(s.key, rank) == true && rank.importance < NotificationManager.IMPORTANCE_DEFAULT
        val app = try {
            packageManager.getApplicationLabel(packageManager.getApplicationInfo(s.packageName, 0)).toString()
        } catch (_: Exception) {
            // Other apps are invisible without a broad permission; the notification carries its own info.
            appInfo(n)?.let { packageManager.getApplicationLabel(it).toString() } ?: s.packageName
        }
        icon(s)
        send(msg("notif", "key" to s.key, "pkg" to s.packageName, "app" to app, "title" to title.take(300),
            "text" to text.take(4000), "reply" to (replyAction(n) != null), "quiet" to (old || silent), "time" to s.postTime))
    }

    @Suppress("DEPRECATION")
    private fun appInfo(n: Notification) =
        n.extras.getParcelable<android.content.pm.ApplicationInfo>("android.appInfo")

    /** Sends each app's icon once per connection. */
    private fun icon(s: StatusBarNotification) {
        val c = conn ?: return
        try {
            out.execute {
                if (!iconsSent.add(s.packageName)) return@execute
                try {
                    val d = appInfo(s.notification)?.loadIcon(packageManager) ?: packageManager.getApplicationIcon(s.packageName)
                    val b = Bitmap.createBitmap(64, 64, Bitmap.Config.ARGB_8888)
                    d.setBounds(0, 0, 64, 64)
                    d.draw(Canvas(b))
                    val png = ByteArrayOutputStream().also { b.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray()
                    c.send(msg("icon", "pkg" to s.packageName, "data" to Base64.encodeToString(png, Base64.NO_WRAP)))
                } catch (e: Exception) { Log.i(TAG, "icon ${s.packageName}: $e") }
            }
        } catch (_: RejectedExecutionException) {}
    }

    private fun replyAction(n: Notification) =
        n.actions?.firstOrNull { a -> a.remoteInputs?.any { it.allowFreeFormInput } == true }

    /** Uses the app's own reply button, so texting needs no SMS permission. */
    private fun reply(key: String, text: String) {
        try {
            val s = activeNotifications.firstOrNull { it.key == key } ?: return toast("That message is gone")
            val a = replyAction(s.notification) ?: return
            val i = Intent()
            val b = Bundle()
            a.remoteInputs.filter { it.allowFreeFormInput }.forEach { b.putCharSequence(it.resultKey, text) }
            RemoteInput.addResultsToIntent(a.remoteInputs, i, b)
            a.actionIntent.send(this, 0, i)
        } catch (e: Exception) {
            Log.w(TAG, "reply: $e")
            toast("Reply from PC failed")
        }
    }

    // --- clipboard (main thread) ---

    private fun gotClip(t: String, quiet: Boolean) {
        val open = onChange != null
        pendingClip = t
        val ok = open || clipboardWritableNow(this)
        Log.i(TAG, "clip from PC: " + if (ok) "written" else "waiting for the app to open")
        if (ok) takeClip(quiet)
        else if (!quiet) toast("Open Abeam to copy the text from your PC")
    }

    fun takeClip(quiet: Boolean = false) {
        val t = pendingClip ?: return
        pendingClip = null
        getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("PC", t))
        if (!quiet) toast("Copied from PC")
    }

    private fun clipText() = getSystemService(ClipboardManager::class.java).primaryClip
        ?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.coerceToText(this)?.toString()?.takeIf { it.isNotEmpty() }

    /**
     * The PC asked for our clipboard. Android lets only the focused window read
     * it, so without the app open we focus an invisible one for a moment.
     */
    private fun giveClip() {
        fun answer(t: String?, problem: String) {
            Log.i(TAG, "clip to PC: " + if (t != null) "sent" else problem)
            send(if (t != null) msg("clip", "text" to t.take(200_000)) else msg("info", "text" to problem))
        }
        clipText()?.let { return answer(it, "") }
        if (getSystemService(KeyguardManager::class.java).isKeyguardLocked) return answer(null, "Unlock the phone first.")
        if (!Settings.canDrawOverlays(this)) return answer(null, "Open Abeam on the phone and allow Display over other apps.")
        val wm = getSystemService(WindowManager::class.java)
        var done = false
        lateinit var v: View
        fun finish(t: String?) {
            if (done) return
            done = true
            try { wm.removeViewImmediate(v) } catch (_: RuntimeException) {}
            answer(t, "The phone's clipboard is empty, or the phone blocked reading it.")
        }
        v = object : View(this) {
            override fun onWindowFocusChanged(has: Boolean) { if (has) post { finish(clipText()) } }
        }
        val p = WindowManager.LayoutParams(1, 1, WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
            WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL or WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or
                WindowManager.LayoutParams.FLAG_ALT_FOCUSABLE_IM, PixelFormat.TRANSLUCENT)
        try {
            wm.addView(v, p)
            main.postDelayed({ finish(null) }, 1500)
        } catch (e: RuntimeException) {
            Log.w(TAG, "overlay: $e")
            answer(null, "The phone blocked reading the clipboard.")
        }
    }

    // --- ring ---

    private val stopRing = Runnable { ring(false) }

    fun ring(on: Boolean) {
        val am = getSystemService(AudioManager::class.java)
        main.removeCallbacks(stopRing)
        ringtone?.stop()
        ringtone = null
        try {
            if (oldVolume >= 0) am.setStreamVolume(AudioManager.STREAM_ALARM, oldVolume, 0)
            oldVolume = -1
            if (!on) return
            val uri = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM) ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)
            val r = RingtoneManager.getRingtone(this, uri) ?: return
            oldVolume = am.getStreamVolume(AudioManager.STREAM_ALARM)
            am.setStreamVolume(AudioManager.STREAM_ALARM, am.getStreamMaxVolume(AudioManager.STREAM_ALARM), 0)
            r.audioAttributes = AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ALARM).build()
            r.isLooping = true
            r.play()
            ringtone = r
            main.postDelayed(stopRing, 60_000)
        } catch (e: RuntimeException) { Log.w(TAG, "ring: $e") }
    }

    // --- files, each on its own connection so notifications never wait ---

    private fun open(m: JSONObject): Conn {
        val pc = prefs.pc ?: throw IOException("not paired")
        val c = if (remote) Conn(tunnelSocket(internet ?: throw IOException("no internet"), prefs.away), pc)
            else connectHere(network ?: throw IOException("no Wi-Fi"), pc)
        try {
            c.timeout(30_000)
            c.send(m.put("id", prefs.id).put("secret", prefs.secret))
        } catch (e: Throwable) { c.close(); throw e }
        return c
    }

    /** One of the PC's photo connections. The PC closes it when it has been quiet for a while. */
    private fun media() {
        try {
            open(msg("media")).use { c ->
                c.timeout(90_000)
                while (running) servePhoto(this, c, c.read())
            }
        } catch (_: EOFException) {
        } catch (e: Exception) { Log.i(TAG, "photos: $e") }
    }

    private val tellPhotos = Runnable { send(msg("photos")) }

    /** Taking one photo causes several changes; tell the PC once. */
    fun photosChanged() { main.removeCallbacks(tellPhotos); main.postDelayed(tellPhotos, 1500) }

    private val photoObserver = object : ContentObserver(main) {
        override fun onChange(self: Boolean) = photosChanged()
    }

    private fun received(name: String) {
        val nm = getSystemService(NotificationManager::class.java)
        if (!nm.areNotificationsEnabled()) return toast("$name saved in Downloads/Abeam")
        // High importance is what makes it pop up.
        nm.createNotificationChannel(NotificationChannel("files", "Files from your PC", NotificationManager.IMPORTANCE_HIGH))
        val tap = PendingIntent.getActivity(this, 0, Intent(this, FolderActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        nm.notify(++fileCount, Notification.Builder(this, "files").setSmallIcon(R.drawable.ic_note).setColor(getColor(R.color.go))
            .setContentTitle(name).setContentText("Saved in Downloads/Abeam. Tap to show the folder.")
            .setContentIntent(tap).setAutoCancel(true).build())
    }

    private fun fetch(id: String) {
        var name = "file"
        try {
            open(msg("get", "key" to id)).use { c ->
                val m = c.read()
                if (m.getString("t") != "file") throw IOException("refused")
                name = m.getString("name")
                val dl = MediaStore.Downloads.EXTERNAL_CONTENT_URI
                val uri = contentResolver.insert(dl, ContentValues().apply {
                    put(MediaStore.Downloads.DISPLAY_NAME, name)
                    put(MediaStore.Downloads.RELATIVE_PATH, "Download/Abeam")
                    put(MediaStore.Downloads.IS_PENDING, 1)
                }) ?: throw IOException("cannot create file")
                try {
                    contentResolver.openOutputStream(uri)!!.use { copyExactly(c.input, it, m.optLong("size")) }
                    contentResolver.update(uri, ContentValues().apply { put(MediaStore.Downloads.IS_PENDING, 0) }, null, null)
                } catch (e: Throwable) { contentResolver.delete(uri, null, null); throw e }
                c.send(msg("ok"))
            }
            received(name)
        } catch (e: Exception) {
            Log.w(TAG, "fetch: $e")
            toast("Could not receive $name")
        }
    }

    /** Opens the file now, while we may read it, and sends it in the background. */
    fun sendUri(u: Uri) {
        val name = contentResolver.query(u, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
            if (it.moveToFirst()) it.getString(0) else null
        } ?: "file"
        val fd = contentResolver.openAssetFileDescriptor(u, "r") ?: throw IOException("unreadable")
        if (fd.length >= 0) {
            upload(name, fd.length, fd.createInputStream()) { fd.close() }
            return
        }
        val tmp = File.createTempFile("share", null, cacheDir) // size unknown: measure it first
        fd.use { f -> f.createInputStream().use { i -> tmp.outputStream().use { i.copyTo(it) } } }
        upload(name, tmp.length(), tmp.inputStream()) { tmp.delete() }
    }

    private fun upload(name: String, size: Long, data: InputStream, done: () -> Unit) = files.execute {
        try {
            data.use { d ->
                open(msg("file", "name" to name, "size" to size)).use { c ->
                    copyExactly(d, c.output(), size)
                    if (c.read().getString("t") != "ok") throw IOException("refused")
                }
            }
            toast("Sent $name")
        } catch (e: Exception) {
            Log.w(TAG, "upload: $e")
            toast("Could not send $name")
        } finally { done() }
    }

    fun toast(s: String) { main.post { Toast.makeText(this, s, Toast.LENGTH_SHORT).show() } }
}

fun copyExactly(from: InputStream, to: OutputStream, size: Long) {
    val buf = ByteArray(65536)
    var left = size
    while (left > 0) {
        val n = from.read(buf, 0, minOf(left, buf.size.toLong()).toInt())
        if (n < 0) throw EOFException()
        to.write(buf, 0, n)
        left -= n
    }
}
