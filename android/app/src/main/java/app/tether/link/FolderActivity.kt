package app.tether.link

import android.app.Activity
import android.app.DownloadManager
import android.content.Intent
import android.os.Bundle
import android.provider.DocumentsContract
import android.util.Log
import android.widget.Toast

/** Behind the "file received" notification: shows the folder in the file manager, never opens the file. */
class FolderActivity : Activity() {
    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        val folder = DocumentsContract.buildDocumentUri("com.android.externalstorage.documents", "primary:Download/Abeam")
        val options = listOf(
            Intent(Intent.ACTION_VIEW).setDataAndType(folder, DocumentsContract.Document.MIME_TYPE_DIR),
            Intent(DownloadManager.ACTION_VIEW_DOWNLOADS),
        )
        val opened = options.any { i ->
            try {
                startActivity(i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                Log.i("Abeam", "folder: ${i.action} ${i.type}")
                true
            } catch (e: Exception) { Log.i("Abeam", "folder: $e"); false }
        }
        if (!opened) Toast.makeText(this, "Look in Downloads/Abeam", Toast.LENGTH_LONG).show()
        finish()
    }
}
