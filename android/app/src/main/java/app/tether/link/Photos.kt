package app.tether.link

import android.Manifest
import android.content.ContentUris
import android.content.Context
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.ImageDecoder
import android.net.Uri
import android.os.Build
import android.provider.MediaStore
import android.util.Size
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.FileNotFoundException

private val IMAGES: Uri = MediaStore.Images.Media.EXTERNAL_CONTENT_URI
private val VIDEOS: Uri = MediaStore.Video.Media.EXTERNAL_CONTENT_URI
private const val MAX_PART = 2 shl 20
private val WEB = setOf("image/jpeg", "image/png", "image/webp", "image/gif")

// Android asks for these two together, as "photos and videos".
val photoPermissions = if (Build.VERSION.SDK_INT >= 33) listOf(Manifest.permission.READ_MEDIA_IMAGES, Manifest.permission.READ_MEDIA_VIDEO)
    else listOf(Manifest.permission.READ_EXTERNAL_STORAGE)

fun allPhotos(c: Context) = photoPermissions.all { c.checkSelfPermission(it) == PackageManager.PERMISSION_GRANTED }

/** Also true when the user picked only some photos (Android 14 and later). */
fun anyPhotos(c: Context) = photoPermissions.any { c.checkSelfPermission(it) == PackageManager.PERMISSION_GRANTED } || Build.VERSION.SDK_INT >= 34 &&
    c.checkSelfPermission(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED) == PackageManager.PERMISSION_GRANTED

/** Answers one request from the PC's Photos tab. */
fun servePhoto(ctx: Context, c: Conn, m: JSONObject) {
    if (!anyPhotos(ctx)) return c.send(msg("info", "text" to "Open Abeam on the phone and allow photos."))
    val kind = m.getString("t")
    fun bytes(b: ByteArray, mime: String) {
        c.send(msg("ok", "size" to b.size, "data" to mime))
        c.output().write(b)
    }
    if (kind == "list") return bytes(photoList(ctx), "application/json")

    val r = ctx.contentResolver
    val key = m.getString("key")
    val uri = ContentUris.withAppendedId(if (key.startsWith("v")) VIDEOS else IMAGES, key.removePrefix("v").toLong())
    if (kind == "part") return servePart(ctx, c, uri, m.optLong("off"), m.optLong("size"))
    // Prepare everything that can fail before the first byte goes out.
    val small: ByteArray?
    try {
        val mime = r.getType(uri) ?: throw FileNotFoundException()
        small = when {
            kind == "thumb" -> jpeg(r.loadThumbnail(uri, Size(360, 360), null), 82)
            kind == "view" && mime !in WEB -> jpeg(ImageDecoder.decodeBitmap(ImageDecoder.createSource(r, uri)) { d, i, _ ->
                d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                val big = maxOf(i.size.width, i.size.height)
                if (big > 4096) d.setTargetSize(maxOf(1, i.size.width * 4096 / big), maxOf(1, i.size.height * 4096 / big))
            }, 92) // HEIC and others that browsers can't show
            else -> null
        }
        if (small == null) {
            val name = r.query(uri, arrayOf(MediaStore.MediaColumns.DISPLAY_NAME), null, null, null)?.use {
                if (it.moveToFirst()) it.getString(0) else null
            } ?: "photo"
            (r.openFileDescriptor(uri, "r") ?: throw FileNotFoundException()).use { fd ->
                val size = fd.statSize
                if (size < 0) throw FileNotFoundException()
                java.io.FileInputStream(fd.fileDescriptor).use { i ->
                    c.send(msg("ok", "size" to size, "name" to name, "data" to mime))
                    try { copyExactly(i, c.output(), size) } catch (e: Exception) { c.close(); throw e }
                }
            }
            return
        }
    } catch (e: Exception) {
        // If the connection broke this fails too and ends the loop.
        return c.send(msg("info", "text" to "The phone can't read that photo."))
    }
    bytes(small, "image/jpeg")
}

/** A piece of a video. "off" in the answer is the size of the whole file. */
private fun servePart(ctx: Context, c: Conn, uri: Uri, from: Long, want: Long) {
    val total: Long
    val mime: String
    val b: ByteArray
    try {
        mime = ctx.contentResolver.getType(uri) ?: throw FileNotFoundException()
        (ctx.contentResolver.openFileDescriptor(uri, "r") ?: throw FileNotFoundException()).use { fd ->
            total = fd.statSize
            b = ByteArray(minOf(want, MAX_PART.toLong(), total - from).coerceAtLeast(0).toInt())
            java.io.FileInputStream(fd.fileDescriptor).use { i ->
                i.channel.position(from)
                java.io.DataInputStream(i).readFully(b)
            }
        }
    } catch (e: Exception) {
        return c.send(msg("info", "text" to "The phone can't read that video."))
    }
    c.send(msg("ok", "size" to b.size, "off" to total, "data" to mime))
    c.output().write(b)
}

private fun jpeg(b: Bitmap, quality: Int): ByteArray {
    val o = ByteArrayOutputStream()
    b.compress(Bitmap.CompressFormat.JPEG, quality, o)
    b.recycle()
    return o.toByteArray()
}

/** Every photo and video, newest first by the time it was taken, like the gallery. */
private fun photoList(ctx: Context): ByteArray {
    val rows = ArrayList<LongArray>() // id, taken, modified, duration or -1 for a photo
    fun read(from: Uri, video: Boolean) {
        val cols = mutableListOf(MediaStore.MediaColumns._ID, MediaStore.MediaColumns.DATE_TAKEN, MediaStore.MediaColumns.DATE_ADDED, MediaStore.MediaColumns.DATE_MODIFIED)
        if (video) cols += MediaStore.MediaColumns.DURATION
        ctx.contentResolver.query(from, cols.toTypedArray(), null, null, null)?.use {
            while (it.moveToNext()) {
                val taken = it.getLong(1)
                rows += longArrayOf(it.getLong(0), if (taken > 0) taken else it.getLong(2) * 1000, it.getLong(3), if (video) it.getLong(4) else -1)
            }
        }
    }
    read(IMAGES, false)
    read(VIDEOS, true)
    rows.sortWith(compareByDescending<LongArray> { it[1] }.thenByDescending { it[0] })
    // IDs are text: JavaScript can't hold every 64-bit number. Videos have a v in front.
    return rows.joinToString(",", "[", "]") {
        if (it[3] < 0) "{\"id\":\"${it[0]}\",\"t\":${it[1]},\"v\":${it[2]}}"
        else "{\"id\":\"v${it[0]}\",\"t\":${it[1]},\"v\":${it[2]},\"d\":${it[3]}}"
    }.toByteArray()
}
