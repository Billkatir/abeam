package app.tether.link

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.content.res.ColorStateList
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.view.Gravity
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.GmsBarcodeScannerOptions
import com.google.mlkit.vision.codescanner.GmsBarcodeScanning
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

private const val PC_APP = "https://github.com/Billkatir/abeam/releases"

class MainActivity : Activity() {
    private lateinit var box: LinearLayout
    private lateinit var prefs: Prefs
    private lateinit var steps: List<Step>
    private val answers by lazy { getSharedPreferences("setup", MODE_PRIVATE) }
    private val main = Handler(Looper.getMainLooper())
    private val tried = HashSet<String>()
    private var found: List<Pc>? = null
    private var searching = false
    private var code: String? = null
    private var pairingWith: Pc? = null
    private var answer = CompletableFuture<Boolean>()
    private var shown: Any? = null

    private val tick = object : Runnable {
        override fun run() { refresh(); main.postDelayed(this, 700) }
    }

    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        prefs = Prefs(this)
        steps = setupSteps(this)
        box = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL; setPadding(dp(20), dp(24), dp(20), dp(24)) }
        val scroll = ScrollView(this).apply { addView(box); isFillViewport = true }
        scroll.setOnApplyWindowInsetsListener { v, i ->
            if (Build.VERSION.SDK_INT >= 30) {
                val s = i.getInsets(WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout())
                v.setPadding(s.left, s.top, s.right, s.bottom)
            }
            i
        }
        setContentView(scroll)
        val light = resources.configuration.uiMode and 0x30 != 0x20
        if (Build.VERSION.SDK_INT >= 30) {
            val m = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS or WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
            window.insetsController?.setSystemBarsAppearance(if (light) m else 0, m)
        } else if (light) @Suppress("DEPRECATION") {
            scroll.systemUiVisibility = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR or View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR
        }
    }

    override fun onResume() {
        super.onResume()
        LinkService.onChange = { runOnUiThread(::refresh) }
        LinkService.instance?.run { ring(false); kick() } // opening the app stops the ringing
        for (s in steps) Log.i("Abeam", "setup ${s.id}: ${s.isOn()}")
        main.post(tick)
    }

    override fun onPause() {
        LinkService.onChange = null
        main.removeCallbacks(tick)
        super.onPause()
    }

    override fun onWindowFocusChanged(has: Boolean) { if (has) LinkService.instance?.takeClip() }

    /** Asks the system about every step, and redraws only when something changed. */
    private fun refresh() {
        if (isDestroyed) return
        val left = steps.filter { s -> !(s.isOn() ?: answers.getBoolean(s.id, false)) && !(s.optional && answers.getBoolean(s.id, false)) }
        val pc = prefs.pc
        val net = LinkService.instance?.network
        if (left.isEmpty() && pc == null && pairingWith == null && found == null && !searching && net != null) search()
        val now = listOf(left.map { it.id }, tried.toList(), pc, LinkService.connected, LinkService.remote, net != null, found, searching, code, pairingWith)
        if (now == shown) return
        shown = now
        box.removeAllViews()
        val c = code
        when {
            c != null -> confirmCode(c)
            pairingWith != null -> {
                title("Connecting to ${pairingWith?.name}")
                card { text("One moment…", dim = true) }
            }
            pc != null -> status(pc, left.firstOrNull())
            left.isNotEmpty() -> {
                title("Set up Abeam")
                text(if (left.size == 1) "Last step" else "${left.size} steps left", dim = true)
                step(left[0])
                left.drop(1).forEach { s -> card { text(s.title, dim = true) }.alpha = .6f }
                getPcApp()
            }
            else -> choosePc(net != null)
        }
    }

    // --- screens ---

    private fun step(s: Step) = card {
        text(s.title, 19f, bold = true)
        text(s.why, dim = true)
        if (s.id in tried) text(s.stillOff, color = R.color.warn)
        button(s.button, true) {
            // Android shows its own dialog only at first; after that the settings page is the way.
            if (tried.add(s.id) && s.permissions.isNotEmpty()) requestPermissions(s.permissions.toTypedArray(), 2) else launch(s.open)
        }
        if (s.optional) button("Skip") { answers.edit().putBoolean(s.id, true).apply(); refresh() }
        else if (s.isOn() == null && s.id in tried) button("I turned it on") { answers.edit().putBoolean(s.id, true).apply(); refresh() }
    }

    private fun status(pc: Pc, missing: Step?) {
        val on = LinkService.connected
        title(pc.name)
        text(if (on && LinkService.remote) "● Connected over the internet" else if (on) "● Connected" else "○ Looking for your PC", 16f, bold = true, color = if (on) R.color.go else R.color.dim)
        missing?.let { head("Needs your attention"); step(it) }
        if (on) card {
            button("Send files", true) {
                launch(listOf(Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*").addCategory(Intent.CATEGORY_OPENABLE)
                    .putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true)), 1)
            }
            button("Get clipboard") { if (LinkService.instance?.send(msg("getclip")) != true) say("PC is not connected") }
            text("Text you copy on the PC arrives here by itself. To send from other apps, tap Share and pick Send to PC.", 14f, dim = true)
        } else card { text(if (prefs.awayOn) "It reconnects by itself when the PC is on and running Abeam." else "It reconnects by itself when both are on the same Wi-Fi and Abeam is running on the PC. To use it anywhere, turn on Connect away from home on the PC.", dim = true) }
        button("Settings") {
            AlertDialog.Builder(this).setTitle("Settings").setItems(arrayOf("Scan a new code", "Unpair ${pc.name}")) { _, i -> if (i == 0) scan() else confirmUnpair(pc) }
                .setNegativeButton("Close", null).show()
        }
    }

    private fun confirmUnpair(pc: Pc) {
        AlertDialog.Builder(this).setMessage("Unpair ${pc.name}? You will have to pair again to use Abeam.")
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Unpair") { _, _ -> found = null; LinkService.instance?.unpair() ?: prefs.forget(); refresh() }.show()
    }

    private fun choosePc(wifi: Boolean) {
        title("Pair your PC")
        text("On the PC, open Abeam and click Pair a phone. Then scan the code it shows.", dim = true)
        button("Scan QR code", true) { scan() }
        getPcApp()
        if (!wifi) return
        text("Or pick a PC on this Wi-Fi", 15f, bold = true, dim = true).apply { setPadding(0, dp(18), 0, 0) }
        found?.forEach { p -> button(p.name) { pair(p) } }
        if (searching) card { text("Searching…", dim = true) }
        else {
            if (found?.isEmpty() == true) card { text("No PC found. If Windows asks about the firewall, allow Abeam.") }
            button("Search again") { search() }
        }
    }

    /** Without the PC app this one does nothing, so say where it is. */
    private fun getPcApp() = card {
        text("Abeam needs its free app on your Windows PC", 17f, bold = true)
        text("On the PC, open this address, download Abeam.exe and run it:", dim = true)
        text(PC_APP.removePrefix("https://"), bold = true).apply { setTextIsSelectable(true) }
        button("Send the link to myself") {
            startActivity(Intent.createChooser(Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, PC_APP), null))
        }
    }

    private fun confirmCode(c: String) {
        title("Same code on your PC?")
        card {
            text(c.chunked(3).joinToString(" "), 44f, bold = true).apply { gravity = Gravity.CENTER; typeface = Typeface.MONOSPACE; contentDescription = c.toList().joinToString(" ") }
            button("Yes, pair", true) { answer.complete(true); code = null; refresh() }
            button("No") { answer.complete(false) }
        }
        text("Confirm on the PC too.", dim = true)
    }

    // --- pieces ---

    private var into: LinearLayout? = null
    private fun dp(n: Int) = (n * resources.displayMetrics.density).toInt()
    private fun shape(fill: Int, line: Int? = null) = GradientDrawable().apply {
        cornerRadius = dp(14).toFloat()
        setColor(getColor(fill))
        line?.let { setStroke(dp(1), getColor(it)) }
    }

    private fun <T : View> add(v: T, top: Int): T {
        (into ?: box).addView(v, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT).apply { topMargin = dp(top) })
        return v
    }

    private fun text(s: String, size: Float = 16f, bold: Boolean = false, dim: Boolean = false, color: Int? = null) = add(TextView(this).apply {
        text = s
        textSize = size
        setTextColor(getColor(color ?: if (dim) R.color.dim else R.color.ink))
        setLineSpacing(0f, 1.15f)
        if (bold) typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)
    }, if (into?.childCount == 0) 0 else 8)

    private fun title(s: String) = text(s, 28f, bold = true).apply { if (Build.VERSION.SDK_INT >= 28) isAccessibilityHeading = true }
    private fun head(s: String) = text(s, 15f, bold = true, color = R.color.warn).apply { setPadding(0, dp(20), 0, 0) }

    private fun card(f: () -> Unit): View {
        val l = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = shape(R.color.card, R.color.line)
            setPadding(dp(18), dp(18), dp(18), dp(18))
        }
        add(l, 14)
        into = l
        try { f() } finally { into = null }
        return l
    }

    private fun button(s: String, main: Boolean = false, f: () -> Unit) = add(Button(this).apply {
        text = s
        isAllCaps = false
        textSize = 16f
        stateListAnimator = null
        minHeight = dp(52)
        setTextColor(getColor(if (main) R.color.on_go else R.color.ink))
        background = RippleDrawable(ColorStateList.valueOf(getColor(R.color.dim) and 0x40FFFFFF), if (main) shape(R.color.go) else shape(R.color.card, R.color.line), null)
        setOnClickListener { f() }
    }, if (into?.childCount == 0) 0 else 14)

    override fun onRequestPermissionsResult(request: Int, permissions: Array<String>, results: IntArray) {
        if (permissions.any { it in photoPermissions }) LinkService.instance?.photosChanged()
    }

    private fun say(s: String) = Toast.makeText(this, s, Toast.LENGTH_LONG).show()

    /** Opens the first screen this phone actually has. */
    private fun launch(options: List<Intent>, request: Int = -1) {
        for (i in options) try {
            startActivityForResult(i, request)
            return
        } catch (e: Exception) { Log.i("Abeam", "no screen for $i: $e") }
        say("Open it from Settings instead")
    }

    // --- actions ---

    @Deprecated("The replacement needs a library")
    override fun onActivityResult(request: Int, result: Int, data: Intent?) {
        if (request != 1 || result != RESULT_OK || data == null) return
        val s = LinkService.instance ?: return
        val many = data.clipData
        val uris = if (many != null) (0 until many.itemCount).map { many.getItemAt(it).uri } else listOfNotNull(data.data)
        Thread { for (u in uris) try { s.sendUri(u) } catch (e: Exception) { s.toast("Could not read that file") } }.start()
    }

    private fun search() {
        val s = LinkService.instance ?: return
        val n = s.network ?: return
        searching = true
        refresh()
        Thread {
            val r = try { discover(n, s.addresses(n)) } catch (e: Exception) { emptyList() }
            runOnUiThread { found = r; searching = false; refresh() }
        }.start()
    }

    private fun scan() {
        val o = GmsBarcodeScannerOptions.Builder().setBarcodeFormats(Barcode.FORMAT_QR_CODE).enableAutoZoom().build()
        GmsBarcodeScanning.getClient(this, o).startScan()
            .addOnSuccessListener { b -> pairByCode(b.rawValue.orEmpty()) }
            .addOnFailureListener { e ->
                Log.i("Abeam", "scanner: $e")
                say("The scanner isn't ready yet. Try again in a minute, or pick the PC from the list on the same Wi-Fi.")
            }
    }

    /** The code holds the PC's fingerprint and a one-time key, so no digits to compare. */
    private fun pairByCode(s: String) {
        val u = Uri.parse(s)
        fun q(k: String) = u.getQueryParameter(k).orEmpty()
        if (u.scheme != "abeam" || u.host != "pair" || !Regex("[0-9a-f]{64}").matches(q("f"))) return say("That isn't an Abeam code")
        val svc = LinkService.instance ?: return say("Allow notification access first")
        val hosts = q("h").split(',').filter { Regex("[0-9.]{7,15}").matches(it) }
        val pc = Pc(q("n").take(60), q("f"), hosts.firstOrNull().orEmpty(), q("p").toIntOrNull() ?: 0)
        val tunnel = q("u")
        pairingWith = pc
        refresh()
        Thread {
            var err: String? = null
            try {
                var used = pc
                var c: Conn? = null
                svc.network?.let { n ->
                    for (h in hosts) try { used = pc.copy(host = h); c = connectHere(n, used); break } catch (_: Exception) {}
                }
                val away = c == null
                if (away) {
                    if (tunnel.isEmpty()) throw Exception("This code only works on the PC's Wi-Fi. Connect to that Wi-Fi, or wait until the PC says Works on any network, then scan again.")
                    for (i in 1..4) try {
                        c = Conn(tunnelSocket(svc.internet ?: throw Exception("No internet on the phone"), tunnel), pc)
                        break
                    } catch (e: Exception) { Log.i("Abeam", "pairing over the tunnel, try $i: ${e.javaClass.simpleName}"); if (i == 4) throw Exception("Can't reach the PC. Try again in a moment."); Thread.sleep(2000) }
                }
                c!!.use {
                    it.send(msg("pairqr", "id" to prefs.id, "name" to "${Build.MANUFACTURER} ${Build.MODEL}", "key" to q("k")))
                    val r = it.read()
                    if (r.getString("t") != "paired") throw Exception(r.optString("text").ifEmpty { "Pairing failed" })
                    prefs.forget()
                    if (away) { prefs.saveAway(tunnel, r.optLong("time")); prefs.setAwayOn(true) }
                    prefs.save(used, r.getString("secret"))
                }
                svc.restart()
            } catch (e: Exception) { err = e.message ?: "Pairing failed" }
            runOnUiThread {
                pairingWith = null
                refresh()
                if (err != null && !isDestroyed) AlertDialog.Builder(this).setTitle("Not paired").setMessage(err).setPositiveButton("OK", null).show()
            }
        }.start()
    }

    private fun pair(pc: Pc) {
        val n = LinkService.instance?.network ?: return
        pairingWith = pc
        val ans = CompletableFuture<Boolean>().also { answer = it }
        refresh()
        Thread {
            var err: String? = null
            try {
                connectHere(n, pc).use { c ->
                    fun next(t: String) = c.read().also {
                        if (it.getString("t") != t) throw Exception(it.optString("text").ifEmpty { "Pairing failed" })
                    }
                    c.send(msg("pair", "id" to prefs.id, "name" to "${Build.MANUFACTURER} ${Build.MODEL}"))
                    val commit = next("commit").getString("n")
                    val mine = randomHex(32)
                    c.send(msg("nonce", "n" to mine))
                    val theirs = next("reveal").getString("n")
                    if (sha256(theirs.toByteArray()).hex() != commit) throw Exception("Pairing failed")
                    runOnUiThread { code = pairCode(pc.id, mine, theirs); refresh() }
                    if (!ans.get(85, TimeUnit.SECONDS)) throw Exception("Pairing cancelled")
                    c.send(msg("confirm"))
                    c.timeout(90_000)
                    prefs.save(pc, next("paired").getString("secret"))
                    LinkService.instance?.restart()
                }
            } catch (e: Exception) { err = e.message ?: "Pairing timed out" }
            runOnUiThread {
                pairingWith = null
                code = null
                err?.let(::say)
                refresh()
            }
        }.start()
    }
}
