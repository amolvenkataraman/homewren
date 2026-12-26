package com.amolven.homewren.core.net

import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.ServerAddress
import kotlinx.serialization.Serializable
import kotlin.io.encoding.Base64
import kotlin.io.encoding.ExperimentalEncodingApi

/**
 * Another address of the same server (spec §4.1), for when the internet is down.
 *
 * - `pinned`: the server's own TLS listener on the LAN, with its own certificate: trusted only when its public key is
 *   in [spki].
 * - `public_cert`: the public name and its normal certificate, at the local IP address [connect] (`ip:port`).
 */
@Serializable
data class LocalRoute(
    val kind: String = "",
    val url: String = "",
    val connect: String? = null,
    val spki: List<String> = emptyList(),
    /** The third-party list's entry for the company whose VPN this address belongs to (`ts.net`); null for none. */
    val via: String? = null,
    /** In the range Tailscale and others use, and the server can't tell whose VPN it is. */
    @kotlinx.serialization.SerialName("via_unknown") val viaUnknown: Boolean = false,
    /** Not on the server's list: the address this phone signed in at. */
    val kept: Boolean = false,
) {
    val pinned: Boolean get() = kind == PINNED

    /** The IP address to dial, for `public_cert`. */
    val connectHost: String? get() = connect?.substringBeforeLast(':')?.removeSurrounding("[", "]")

    /** The host whose network counts: where the phone connects to. */
    val host: String get() = (if (pinned) Urls.parse(url)?.host else connectHost).orEmpty()

    /** As shown to people: `192.168.1.10:8443`. */
    val shown: String get() = if (pinned) url.substringAfter("://") else connect.orEmpty()

    companion object {
        const val PINNED = "pinned"
        const val PUBLIC_CERT = "public_cert"
    }
}

/** `GET /addresses` (§4.1). */
@Serializable
data class AddressList(
    val key: String = "",
    val fingerprint: String = "",
    val public: String? = null,
    val api: String? = null,
    val addresses: List<LocalRoute> = emptyList(),
)

object Routes {
    private val ipv4 = Regex("""^\d{1,3}(\.\d{1,3}){3}$""")

    private fun isIp(h: String) = ipv4.matches(h) || ':' in h

    /**
     * The addresses worth keeping from a server's answer: only when it names the key this phone already holds, only
     * https, and in a form the app can check. [origin] is the session's public address.
     */
    fun usable(list: AddressList, pin: TlsPin?, origin: String): List<LocalRoute> {
        if (pin == null || list.key != pin.key) return emptyList()
        return list.addresses.filter { r ->
            val a = ServerAddress.parse(r.url)
            when {
                a == null || a.plainHttp || a.origin != r.url -> false
                r.pinned -> r.spki.isNotEmpty() && r.spki.all { it.startsWith("sha256/") }
                r.kind == LocalRoute.PUBLIC_CERT -> {
                    // The public name only: a certificate for some other name says nothing about this server.
                    val u = Urls.parse(r.url)
                    u?.host == Urls.parse(origin)?.host && r.connectHost?.let(::isIp) == true &&
                        r.connect?.substringAfterLast(':')?.toIntOrNull() == u?.port
                }
                else -> false
            }
        }.distinct().take(MAX)
    }

    /** An IPv4 address in 100.64.0.0/10, which Tailscale and other VPNs hand out. */
    fun sharedRange(host: String): Boolean =
        ipv4.matches(host) && host.startsWith("100.") && host.split('.')[1].toInt() in 64..127

    /** An address that only means something on a network at home (or a VPN), never on mobile data. */
    fun atHomeOnly(host: String): Boolean {
        val h = host.lowercase()
        if (ipv4.matches(h)) {
            val (a, b) = h.split('.').map { it.toIntOrNull() ?: return true }
            return a == 10 || a == 127 || (a == 172 && b in 16..31) || (a == 192 && b == 168) || (a == 169 && b == 254) || (a == 100 && b in 64..127)
        }
        if (':' in h) return h == "::1" || h.startsWith("fc") || h.startsWith("fd") || Regex("^fe[89ab]").containsMatchIn(h)
        return '.' !in h || h.endsWith(".local") || h.endsWith(".lan") || h.endsWith(".home") || h.endsWith(".internal") || h.endsWith(".home.arpa")
    }

    /**
     * Whether to try [r] on whatever network the phone has, mobile data included: an address on the internet, or the
     * one this phone signed in at ([origin]), which has worked over that network.
     */
    fun anywhere(r: LocalRoute, origin: String): Boolean = r.kept || r.url == origin || !atHomeOnly(r.host)

    /**
     * The addresses to keep from [list], and with them the one this phone signed in at ([kept], if any): it works, so
     * it stays even when the server doesn't list it (a name on the router, the machine around a container).
     */
    fun keep(list: AddressList, pin: TlsPin?, origin: String, kept: LocalRoute?): List<LocalRoute> {
        val listed = usable(list, pin, origin).map { it.copy(kept = false) }
        if (kept == null || listed.any { it.url == kept.url && it.pinned }) return listed
        // Every address of the server's own listener has the same certificate.
        val spki = listed.firstOrNull { it.pinned }?.spki ?: kept.spki
        return listed + kept.copy(kept = true, spki = spki, viaUnknown = sharedRange(kept.host))
    }

    /**
     * Whether the server that answered at [route] is this phone's: its signed statement [st] checked against the key
     * the phone holds (§4.1 "Using them"). Anything else than a clean result means the address isn't the server here.
     *
     * On a pinned address a phone that can't read its channel binding (Android 10 and 11) still has proof: the server
     * signed that the key of the certificate it saw ([TlsSeen.spki]) is its own, and only the holder of that key
     * could finish the handshake. That also makes the time in the statement beside the point, unless the certificate
     * wasn't known before ([known] false).
     */
    fun check(route: LocalRoute, st: TlsStatement?, pin: TlsPin, verify: (String, String, String) -> Boolean, seen: TlsSeen, known: Boolean = true): TlsResult? {
        if (st == null) return null
        val mine = route.pinned && st.tls == TlsStatement.AT_SERVER && seen.spki != null && seen.spki in st.spki && seen.spki in route.spki
        val r = TlsBinding.check(st, pin, verify, seen, fresh = mine && known)
        if (route.pinned) {
            if (!mine) return null
            return when (r.check) {
                TlsCheck.EndToEnd -> r
                TlsCheck.Unchecked -> r.copy(check = TlsCheck.EndToEnd)
                else -> null
            }
        }
        return r.takeIf { it.check == TlsCheck.EndToEnd || it.check == TlsCheck.ProxyPin || it.check == TlsCheck.Unchecked }
    }

    /**
     * A file URL from the server for the address in use: the server writes them with its public [publicApi] prefix,
     * and signs the path and query, not the host (§4.1). Any other URL is left alone.
     *
     * Older servers without a public address don't say what that prefix is; their file URLs name the machine itself
     * (`https://localhost:8443`), which from here can only mean the server.
     */
    fun fileUrl(url: String, publicApi: String, api: String): String {
        val from = publicApi.trimEnd('/') + "/"
        if (publicApi != api && url.startsWith(from)) return api.trimEnd('/') + "/" + url.substring(from.length)
        val rest = itself.matchAt(url, 0)?.let { url.substring(it.range.last + 1) } ?: return url
        return api.trimEnd('/') + "/media/" + rest
    }

    private val itself = Regex("""https?://(localhost|127\.\d+\.\d+\.\d+)(:\d+)?/v1/media/""")

    private const val MAX = 16
}

/** Where the app is connected now, for the screens: at a [local] address or the public one; [at] as shown to people. */
data class ReachState(val local: Boolean, val at: String, val via: String? = null, val viaUnknown: Boolean = false)

/** Who answered at an address nobody vouches for yet: its key and what a person compares. */
data class ServerIdentity(val origin: String, val key: String, val fingerprint: String, val spki: String)

/**
 * A pairing code (§4.1): `hfcppair1:` and base64url JSON with an address of the server and its long-term key, from a
 * device already signed in.
 */
@OptIn(ExperimentalEncodingApi::class)
@Serializable
data class PairingCode(val url: String = "", val key: String = "", val name: String? = null) {
    fun encode(): String = PREFIX + b64.encode(Hfcp.json.encodeToString(serializer(), this).encodeToByteArray())

    companion object {
        const val PREFIX = "hfcppair1:"

        private val b64 = Base64.UrlSafe.withPadding(Base64.PaddingOption.ABSENT_OPTIONAL)

        fun isOne(input: String): Boolean = input.trim().startsWith(PREFIX, ignoreCase = true)

        /** Null when it isn't a pairing code for an https server with an Ed25519 key. */
        fun parse(input: String): PairingCode? {
            if (!isOne(input) || input.length > 4096) return null
            val c = runCatching {
                Hfcp.json.decodeFromString(serializer(), b64.decode(input.trim().substring(PREFIX.length)).decodeToString())
            }.getOrNull() ?: return null
            val a = ServerAddress.parse(c.url) ?: return null
            if (a.plainHttp || !c.key.startsWith("ed25519:") || c.key.length > 100) return null
            return c.copy(url = a.origin)
        }
    }
}
