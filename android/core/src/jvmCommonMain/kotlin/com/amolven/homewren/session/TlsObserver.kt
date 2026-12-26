package com.amolven.homewren.session

import java.security.MessageDigest
import java.security.cert.Certificate
import java.security.cert.X509Certificate
import com.amolven.homewren.core.net.TlsStatement
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import okhttp3.CertificatePinner
import okhttp3.Interceptor
import okhttp3.OkHttpClient
import okhttp3.Response
import okhttp3.TlsVersion

/**
 * For the security lock (spec §5.4): which hosts' certificates chain to a CA someone installed on this device
 * (on Android: Settings › Security › Install a certificate) rather than one it shipped with. The app trusts both, and a household's own CA is a fine way to run a server, but whoever controls that CA
 * can mint a certificate for any name, so the lock shows amber and says so.
 *
 * A network interceptor on the shared client sees every TLS handshake the app makes: the API, the WebSocket (calls'
 * signalling included) and images. Each host is checked once per certificate.
 */
object TlsObserver {
    private const val TAG = "HomewrenTls"

    private val _userCaHosts = MutableStateFlow<Set<String>>(emptySet())

    /** Hosts whose current certificate chains to a user-installed CA (and to no CA the phone came with). */
    val userCaHosts: StateFlow<Set<String>> get() = _userCaHosts

    private val seen = HashMap<String, String>() // host to the fingerprint of the certificate last checked

    /** Headers the interceptor adds to a `GET /tls-binding` response: this phone's side of that very connection. */
    const val LOCAL_BINDING = "Hfcp-Local-Binding"
    const val LOCAL_SPKI = "Hfcp-Local-Spki"
    const val LOCAL_TLS = "Hfcp-Local-Tls"
    private const val LOCAL_PREFIX = "Hfcp-Local-"

    val interceptor = Interceptor { chain ->
        val connection = chain.connection()
        val handshake = connection?.handshake()
        if (handshake != null) observe(chain.request().url.host, handshake.peerCertificates)
        // Only this interceptor may say what the phone saw: the same headers from the network (the server, or
        // anything in between) are dropped first. Otherwise a phone that can't read its own binding (a socket without
        // the exporter) or plain http would take the other side's word for it.
        val response = chain.proceed(chain.request()).let { r ->
            if (r.headers.names().any { it.startsWith(LOCAL_PREFIX, ignoreCase = true) }) {
                r.newBuilder().removeHeader(LOCAL_BINDING).removeHeader(LOCAL_SPKI).removeHeader(LOCAL_TLS).build()
            } else {
                r
            }
        }
        if (handshake == null || !chain.request().url.encodedPath.endsWith("/tls-binding")) return@Interceptor response
        // Spec §5.4: the server signs where TLS ended for this connection; the app compares it with its own side.
        val binding = (connection.socket() as? SSLSocket)?.takeIf { handshake.tlsVersion == TlsVersion.TLS_1_3 }?.let(::exporter)
        // OkHttp leaves the list empty for a certificate no authority signed (a pinned local address): ask the socket.
        val leaf = handshake.peerCertificates.firstOrNull()
            ?: runCatching { (connection.socket() as? SSLSocket)?.session?.peerCertificates?.firstOrNull() }.getOrNull()
        val spki = (leaf as? X509Certificate)?.let { CertificatePinner.pin(it) }
        response.newBuilder().apply {
            binding?.let { header(LOCAL_BINDING, it) }
            spki?.let { header(LOCAL_SPKI, it) }
            header(LOCAL_TLS, handshake.tlsVersion.javaName)
        }.build()
    }

    /** RFC 9266's channel binding for [socket] (base64url), or null where the platform can't give it: then the check stays unchecked. */
    private fun exporter(socket: SSLSocket): String? = runCatching {
        // The context is empty, not absent (RFC 9266).
        val b = exportKeyingMaterial(socket, TlsStatement.EXPORTER_LABEL, ByteArray(0), TlsStatement.EXPORTER_SIZE) ?: return null
        java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(b)
    }.getOrNull()

    private fun observe(host: String, chain: List<Certificate>) {
        val certs = chain.filterIsInstance<X509Certificate>()
        val leaf = certs.firstOrNull() ?: return
        val print = MessageDigest.getInstance("SHA-256").digest(leaf.encoded).joinToString("") { "%02x".format(it) }
        synchronized(seen) {
            if (seen[host] == print) return
            seen[host] = print
        }
        val cas = runCatching { deviceCas() }.getOrNull()
        val userOnly = cas != null && anchoredBy(certs, cas.installed) && !anchoredBy(certs, cas.shipped)
        if (userOnly) note(TAG, "$host: certificate from a CA installed on this device")
        _userCaHosts.value = if (userOnly) _userCaHosts.value + host else _userCaHosts.value - host
    }

    /** Whether any cert in [chain] is, or is signed by, one of [cas]. */
    private fun anchoredBy(chain: List<X509Certificate>, cas: List<X509Certificate>): Boolean =
        chain.any { c ->
            cas.any { ca ->
                ca == c || (c.issuerX500Principal == ca.subjectX500Principal && runCatching { c.verify(ca.publicKey) }.isSuccess)
            }
        }
}

/** The certificate authorities the device trusts: the ones it [shipped] with, and the ones someone [installed] on it. */
internal class DeviceCas(val shipped: List<X509Certificate>, val installed: List<X509Certificate>)

internal expect fun deviceCas(): DeviceCas

/**
 * The TLS exporter (RFC 5705) of [socket]'s connection, or null where the platform doesn't have it. Android: the
 * platform's own sockets from Android 12 on. The desktop: Java 25 and later, which its packages carry.
 */
internal expect fun exportKeyingMaterial(socket: SSLSocket, label: String, context: ByteArray, size: Int): ByteArray?

/** Makes the client trust what the device trusts, where OkHttp doesn't do that by itself. */
internal expect fun OkHttpClient.Builder.withDeviceTrust(): OkHttpClient.Builder

/** A line in the device's own log. */
internal expect fun note(tag: String, message: String)
