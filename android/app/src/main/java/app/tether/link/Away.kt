package app.tether.link

import android.net.Network
import android.util.Base64
import android.util.Log
import org.json.JSONObject
import java.io.DataInputStream
import java.io.EOFException
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.URL
import java.net.UnknownHostException
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

/**
 * Opens a WebSocket to the PC's tunnel and returns an ordinary socket for it.
 * The pinned TLS of [Conn] then runs inside, so the tunnel can't read anything.
 */
fun tunnelSocket(network: Network, address: String): Socket {
    val u = URL(address)
    if (u.protocol != "https") throw IOException("bad address")
    val raw = network.socketFactory.createSocket()
    try {
        raw.connect(InetSocketAddress(lookUp(network, u.host), 443), 8000)
        raw.tcpNoDelay = true
        raw.soTimeout = 15000
        val tls = (SSLSocketFactory.getDefault() as SSLSocketFactory).createSocket(raw, u.host, 443, true) as SSLSocket
        tls.sslParameters = tls.sslParameters.apply { endpointIdentificationAlgorithm = "HTTPS" }
        tls.startHandshake()
        val key = Base64.encodeToString(ByteArray(16).also { SecureRandom().nextBytes(it) }, Base64.NO_WRAP)
        val out = tls.outputStream
        out.write(("GET ${u.path} HTTP/1.1\r\nHost: ${u.host}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
            "Sec-WebSocket-Key: $key\r\nSec-WebSocket-Version: 13\r\n\r\n").toByteArray())
        val input = DataInputStream(tls.inputStream.buffered(32768))
        if (!line(input).startsWith("HTTP/1.1 101")) throw IOException("the tunnel is not answering")
        while (line(input).isNotEmpty()) { /* headers */ }
        raw.soTimeout = 0 // Conn does the timing out

        // A loopback pair turns the WebSocket into a plain socket.
        val near = Socket()
        val far: Socket
        ServerSocket(0, 1, InetAddress.getByName("127.0.0.1")).use { s ->
            s.soTimeout = 3000
            near.connect(s.localSocketAddress, 3000)
            far = s.accept()
            if (far.port != near.localPort) { far.close(); near.close(); throw IOException("another app got in the way") }
        }
        val sendLock = Any()
        fun frame(op: Int, b: ByteArray, n: Int) {
            val head = when {
                n < 126 -> byteArrayOf((0x80 or op).toByte(), (0x80 or n).toByte())
                n < 65536 -> byteArrayOf((0x80 or op).toByte(), 0xFE.toByte(), (n shr 8).toByte(), n.toByte())
                else -> throw IOException("frame too large")
            }
            val mask = ByteArray(4).also { SecureRandom().nextBytes(it) }
            val f = ByteArray(head.size + 4 + n)
            head.copyInto(f)
            mask.copyInto(f, head.size)
            for (i in 0 until n) f[head.size + 4 + i] = (b[i].toInt() xor mask[i and 3].toInt()).toByte()
            synchronized(sendLock) { out.write(f) }
        }
        fun end() { for (s in listOf(raw, far)) try { s.close() } catch (_: IOException) {} }
        fun pump(name: String, f: () -> Unit) = Thread({ try { f() } catch (_: Exception) {} finally { end() } }, name).start()
        pump("tunnel-up") {
            val b = ByteArray(32768)
            val i = far.getInputStream()
            while (true) {
                val n = i.read(b)
                if (n < 0) break
                frame(2, b, n)
            }
        }
        pump("tunnel-down") {
            val o = far.getOutputStream()
            val b = ByteArray(32768)
            while (true) {
                val op = input.readUnsignedByte() and 15
                val l = input.readUnsignedByte()
                if (l and 0x80 != 0) throw IOException("bad frame")
                var left = when (l) { 126 -> input.readUnsignedShort().toLong(); 127 -> input.readLong(); else -> l.toLong() }
                if (op >= 8) {
                    if (left > 125) throw IOException("bad frame")
                    val c = ByteArray(left.toInt()).also { input.readFully(it) }
                    if (op == 8) break
                    if (op == 9) frame(10, c, c.size)
                    continue
                }
                while (left > 0) {
                    val n = input.read(b, 0, minOf(left, b.size.toLong()).toInt())
                    if (n < 0) throw EOFException()
                    o.write(b, 0, n)
                    left -= n
                }
            }
        }
        return near
    } catch (e: Throwable) {
        raw.close()
        throw e
    }
}

/** The address is new each time, and the network's own DNS may not know it yet. Then ask Cloudflare, which runs it. */
private fun lookUp(network: Network, host: String): InetAddress = try {
    network.getByName(host)
} catch (e: UnknownHostException) {
    Log.i("Abeam", "tunnel name unknown here, asking Cloudflare")
    val c = network.openConnection(URL("https://1.1.1.1/dns-query?type=A&name=$host")) as HttpURLConnection
    try {
        c.connectTimeout = 5000
        c.readTimeout = 5000
        c.setRequestProperty("Accept", "application/dns-json")
        val a = JSONObject(c.inputStream.use { String(it.readBytes()) }).optJSONArray("Answer") ?: throw e
        val ip = (0 until a.length()).map { a.getJSONObject(it) }.firstOrNull { it.optInt("type") == 1 }?.optString("data") ?: throw e
        if (!Regex("[0-9]{1,3}(\\.[0-9]{1,3}){3}").matches(ip)) throw e
        InetAddress.getByName(ip)
    } finally { c.disconnect() }
}

private fun line(i: InputStream): String {
    val s = StringBuilder()
    while (true) {
        val c = i.read()
        if (c < 0) throw EOFException()
        if (c == '\n'.code) return s.toString().trimEnd('\r')
        if (s.length > 8000) throw IOException("bad answer")
        s.append(c.toChar())
    }
}

class Note(val url: String, val time: Long)

/** The PC leaves its newest address, encrypted with the pairing secret, on ntfy.sh. */
fun readMailbox(network: Network, secret: String): Note? {
    val topic = sha256("abeam-mailbox|$secret".toByteArray()).copyOf(16).hex()
    val key = SecretKeySpec(sha256("abeam-away-key|$secret".toByteArray()), "AES")
    val c = network.openConnection(URL("https://ntfy.sh/$topic/json?poll=1&since=12h")) as HttpURLConnection
    try {
        c.connectTimeout = 8000
        c.readTimeout = 8000
        if (c.responseCode != 200) return null
        val text = c.inputStream.use { i -> val b = java.io.ByteArrayOutputStream(); val buf = ByteArray(8192)
            while (b.size() < 256_000) { val n = i.read(buf); if (n < 0) break; b.write(buf, 0, n) }
            b.toString("UTF-8") }
        return text.lines().mapNotNull { l ->
            try { // anything we can't decrypt is somebody else's and is ignored
                val b = Base64.decode(JSONObject(l).getString("message"), Base64.DEFAULT)
                val a = Cipher.getInstance("AES/GCM/NoPadding")
                a.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, b, 0, 12))
                val o = JSONObject(String(a.doFinal(b, 12, b.size - 12)))
                Note(o.getString("u"), o.getLong("t"))
            } catch (_: Exception) { null }
        }.maxByOrNull { it.time }
    } finally { c.disconnect() }
}
