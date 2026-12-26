package app.tether.link

import android.content.Context
import android.net.Network
import org.json.JSONObject
import java.io.DataInputStream
import java.io.IOException
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.NetworkInterface
import java.net.Socket
import java.net.SocketTimeoutException
import java.nio.ByteBuffer
import java.security.MessageDigest
import java.security.SecureRandom
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket
import javax.net.ssl.X509TrustManager

const val UDP_PORT = 47801
const val MAX_FRAME = 1 shl 20

data class Pc(val name: String, val id: String, val host: String, val port: Int)

fun ByteArray.hex() = joinToString("") { "%02x".format(it) }
fun sha256(b: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(b)
fun randomHex(n: Int) = ByteArray(n).also { SecureRandom().nextBytes(it) }.hex()
fun msg(t: String, vararg kv: Pair<String, Any?>) = JSONObject().put("t", t).apply { kv.forEach { (k, v) -> put(k, v) } }

/** What is remembered about the paired PC. */
class Prefs(c: Context) {
    private val p = c.getSharedPreferences("link", Context.MODE_PRIVATE)
    val id: String
        get() = p.getString("id", null) ?: randomHex(16).also { p.edit().putString("id", it).apply() }
    val secret: String? get() = p.getString("secret", null)
    val pc: Pc?
        get() = if (secret == null) null
        else Pc(p.getString("name", "")!!, p.getString("fp", "")!!, p.getString("host", "")!!, p.getInt("port", 0))

    fun save(pc: Pc, secret: String) = p.edit().putString("name", pc.name).putString("fp", pc.id)
        .putString("host", pc.host).putInt("port", pc.port).putString("secret", secret).apply()

    fun moved(pc: Pc) = p.edit().putString("host", pc.host).putInt("port", pc.port).apply()
    /** Where the PC can be reached from other networks; empty when that is off. */
    val away: String get() = p.getString("away", "")!!
    val awayTime: Long get() = p.getLong("awayTime", 0)
    fun saveAway(url: String, time: Long) = p.edit().putString("away", url).putLong("awayTime", time).apply()
    val awayOn: Boolean get() = p.getBoolean("awayOn", false)
    fun setAwayOn(on: Boolean) = p.edit().putBoolean("awayOn", on).apply()

    fun forget() = p.edit().remove("secret").remove("away").remove("awayTime").remove("awayOn").apply()
}

/** One encrypted connection. The PC's certificate must match [Pc.id], also while pairing. */
class Conn(private val raw: Socket, pc: Pc) : AutoCloseable {
    private val ssl: SSLSocket
    val input: DataInputStream

    init {
        try {
            raw.tcpNoDelay = true
            raw.soTimeout = 15000
            val ctx = SSLContext.getInstance("TLS")
            ctx.init(null, arrayOf(Pinned(pc.id)), null)
            ssl = ctx.socketFactory.createSocket(raw, pc.host, pc.port, true) as SSLSocket
            ssl.startHandshake()
            input = DataInputStream(ssl.inputStream.buffered(32768))
        } catch (e: Throwable) {
            raw.close()
            throw e
        }
    }

    fun timeout(ms: Int) { ssl.soTimeout = ms }

    @Synchronized
    fun send(o: JSONObject) {
        val b = o.toString().toByteArray()
        if (b.size > MAX_FRAME) throw IOException("message too large")
        ssl.outputStream.write(ByteBuffer.allocate(4 + b.size).putInt(b.size).put(b).array())
    }

    fun output() = ssl.outputStream

    fun read(): JSONObject {
        val n = input.readInt()
        if (n < 0 || n > MAX_FRAME) throw IOException("bad frame")
        return JSONObject(String(ByteArray(n).also { input.readFully(it) }))
    }

    // Closing the raw socket never blocks on a dead peer.
    override fun close() = raw.close()
}

/** Tied to the Wi-Fi network: otherwise Android may route over mobile data. */
fun connectHere(network: Network, pc: Pc): Conn {
    val s = network.socketFactory.createSocket()
    try { s.connect(InetSocketAddress(pc.host, pc.port), 4000) } catch (e: Throwable) { s.close(); throw e }
    return Conn(s, pc)
}

private class Pinned(private val fp: String) : X509TrustManager {
    override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) {
        if (chain.isEmpty() || sha256(chain[0].encoded).hex() != fp) throw CertificateException("not the paired PC")
    }

    override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String) = throw CertificateException()
    override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
}

/** Asks the local network which PCs run Abeam. Stops early once [want] answers. */
fun discover(network: Network, addresses: List<InetAddress>, want: String? = null, ms: Int = 1500): List<Pc> {
    val found = LinkedHashMap<String, Pc>()
    DatagramSocket().use { s ->
        network.bindSocket(s)
        s.broadcast = true
        val targets = mutableListOf(InetAddress.getByName("255.255.255.255"))
        for (a in addresses.filterIsInstance<Inet4Address>()) {
            NetworkInterface.getByInetAddress(a)?.interfaceAddresses?.mapNotNullTo(targets) { it.broadcast }
        }
        val q = "ABEAM?".toByteArray()
        val end = System.nanoTime() + ms * 1_000_000L
        var resend = 0L
        val buf = ByteArray(1024)
        while (System.nanoTime() < end) {
            if (System.nanoTime() > resend) {
                for (t in targets) try { s.send(DatagramPacket(q, q.size, t, UDP_PORT)) } catch (_: IOException) {}
                resend = System.nanoTime() + 500_000_000L
            }
            s.soTimeout = 200
            val p = DatagramPacket(buf, buf.size)
            try { s.receive(p) } catch (_: SocketTimeoutException) { continue }
            try {
                val o = JSONObject(String(buf, 0, p.length))
                val pc = Pc(o.getString("name").take(60), o.getString("id"), p.address.hostAddress!!, o.getInt("port"))
                found[pc.id] = pc
                if (pc.id == want) return listOf(pc)
            } catch (_: Exception) { /* not one of ours */ }
        }
    }
    return if (want == null) found.values.toList() else emptyList()
}

/** Both screens show this. It covers the certificate, so a middleman makes the codes differ. */
fun pairCode(fp: String, phoneNonce: String, pcNonce: String): String {
    val h = sha256("abeam-pair|$fp|$phoneNonce|$pcNonce".toByteArray())
    return "%06d".format((ByteBuffer.wrap(h).int.toLong() and 0xffffffffL) % 1000000)
}
