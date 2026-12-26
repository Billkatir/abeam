package app.tether.link

import android.app.Activity
import android.content.ContentResolver
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.widget.Toast

/** "Send to PC" in the share menu. */
class ShareActivity : Activity() {
    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        val s = LinkService.instance
        if (s == null || !LinkService.connected) {
            Toast.makeText(this, "PC is not connected", Toast.LENGTH_SHORT).show()
            finish()
            return
        }
        val uris = streams().filter { it.scheme == ContentResolver.SCHEME_CONTENT } // never file:// into our own data
        val text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT)
        if (uris.isEmpty()) {
            if (text != null && s.send(msg("clip", "text" to text.toString().take(200_000)))) s.toast("Copied to PC")
            finish()
            return
        }
        // Our right to read these ends with this activity, so open them before closing it.
        Thread {
            for (u in uris) try { s.sendUri(u) } catch (e: Exception) { s.toast("Could not read that file") }
            runOnUiThread { finish() }
        }.start()
    }

    @Suppress("DEPRECATION")
    private fun streams(): List<Uri> =
        if (intent.action == Intent.ACTION_SEND_MULTIPLE) intent.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM).orEmpty()
        else listOfNotNull(intent.getParcelableExtra(Intent.EXTRA_STREAM))
}
