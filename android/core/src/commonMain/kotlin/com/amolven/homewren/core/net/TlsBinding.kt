package com.amolven.homewren.core.net

import kotlinx.serialization.Serializable

/**
 * Spec §5.4, detecting TLS termination: the server's signed statement of where this connection's TLS ended
 * (`GET /tls-binding`), and what the app concludes by comparing it with its own side of the connection.
 *
 * - `tls: "server"`: the server terminated TLS itself and signs the connection's RFC 9266 channel binding (the TLS 1.3
 *   exporter `EXPORTER-Channel-Binding`, 32 bytes). The app computes the same value on its socket. Equal: one TLS
 *   session from the phone to the server, so nobody in between decrypted it. A terminating proxy (Cloudflare, ngrok
 *   HTTP) runs two sessions, so the values differ, and it can't re-sign the statement without the server's key.
 * - `tls: "proxy"`: the operator's own reverse proxy (Caddy) terminated TLS; the statement lists its key pins.
 * - `tls: "none"`: test mode.
 *
 * The signature only means something against a key the app already holds: pinned from a QR code or a fingerprint
 * the person compared ([TlsPin.verified]), or on first use. A first-use pin made through a decrypting proxy could be
 * the proxy's own key, so it can show that something decrypts (red) but never vouch that nothing does.
 */
@Serializable
data class TlsStatement(
    val v: Int = 1,
    val key: String = "",
    val fingerprint: String = "",
    val host: String = "",
    val tls: String = "",
    val binding: String? = null,
    val spki: List<String> = emptyList(),
    val time: Long = 0,
    val sig: String = "",
    /** The nonce this phone sent, and the signature that covers it too: the statement was made just now. */
    val nonce: String? = null,
    @kotlinx.serialization.SerialName("nonce_sig") val nonceSig: String? = null,
) {
    /** What [sig] covers, one field per line (the server's `tlsbind.Statement.Text`). */
    fun signedText(): String = text("HFCP-TLS-v1")

    /** What [nonceSig] covers: the same fields and the nonce. */
    fun nonceText(): String = text("HFCP-TLS-v2") + "\n" + nonce.orEmpty()

    private fun text(kind: String): String = listOf(
        kind,
        host.lowercase(),
        tls,
        binding?.ifEmpty { null } ?: "-",
        spki.sorted().joinToString(",").ifEmpty { "-" },
        time.toString(),
    ).joinToString("\n")

    companion object {
        const val AT_SERVER = "server"
        const val AT_PROXY = "proxy"
        const val NONE = "none"

        /** RFC 9266's label and length; the context is empty (zero bytes, not "no context"). */
        const val EXPORTER_LABEL = "EXPORTER-Channel-Binding"
        const val EXPORTER_SIZE = 32
    }
}

/** The server key the app holds for this server: `ed25519:…`, and whether the person verified it out of band. */
@Serializable
data class TlsPin(val key: String, val fingerprint: String = "", val verified: Boolean = false)

/**
 * The phone's own side of the connection it asked on: the [host] (and port) it sent the request to, the TLS version
 * it negotiated ([tls], `TLSv1.3`, or null for plain HTTP), its channel [binding] (null when the phone can't read it),
 * the leaf certificate's pin [spki] as it saw it, its clock in Unix seconds, and the [nonce] it sent.
 */
data class TlsSeen(val host: String, val tls: String?, val binding: String?, val spki: String?, val now: Long, val nonce: String? = null)

/** What the app concluded about its connection. */
enum class TlsCheck {
    /** No pin, no statement, or the phone can't read its own side (Android before 10): the list decides. */
    Unchecked,

    /** The bindings match: no third party decrypted this connection. */
    EndToEnd,

    /** The operator's own proxy's key: consistent with no third party, but not proof. */
    ProxyPin,

    /**
     * Another TLS session or key on the phone's side, or a statement something in between stripped, broke or
     * replayed (another host, another time, `none` over TLS, TLS 1.2 where the server says it ends TLS itself):
     * something in between decrypts.
     */
    Terminated,

    /** The statement names another key than the pinned one: someone substituted it, or the server got a new key. */
    KeyChanged,
}

/**
 * The check's result for the lock: [check], the pin it used, and the server's fingerprint to show. [blocked]: the
 * check couldn't run because the statement never arrived (an error status, or something that isn't a statement in
 * its place), which is what a middlebox hiding from the check would do. The lock is then amber, never green. A
 * network failure is not that, and leaves the last result.
 */
data class TlsResult(val check: TlsCheck, val pin: TlsPin? = null, val fingerprint: String? = null, val blocked: Boolean = false) {
    /** It can vouch that nothing decrypts: end to end, against a key the person verified. */
    val vouches: Boolean get() = check == TlsCheck.EndToEnd && pin?.verified == true
}

object TlsBinding {
    /**
     * How far a statement's time may be from the phone's clock (seconds), when nothing better shows that it was made
     * just now: an older server, which ignores the nonce.
     */
    const val MAX_SKEW = 300L

    /** A Host value without its port, lowercased. */
    internal fun hostOnly(h: String): String {
        var x = h.trim().lowercase()
        x = when {
            x.startsWith("[") -> x.substringAfter("[").substringBefore("]")
            x.count { it == ':' } == 1 -> x.substringBefore(':')
            else -> x
        }
        return x.trimEnd('.')
    }

    /**
     * The app's side: [st] as received; [pin] the key the app holds; [verify] checks an Ed25519 signature (the
     * platform's, or the app's own); [seen] the phone's own side of that connection. Once a key is pinned it fails
     * closed (spec §5.4): whatever a party in the middle does to the statement is [TlsCheck.Terminated].
     *
     * The statement has to be about now, but the server's clock need not be right (no internet, no time server): its
     * binding is this connection's own, or it signed the phone's nonce. [fresh]: the caller has proof of its own.
     */
    fun check(
        st: TlsStatement?, pin: TlsPin?, verify: (key: String, text: String, sig: String) -> Boolean, seen: TlsSeen, fresh: Boolean = false,
    ): TlsResult {
        if (st == null || pin == null) return TlsResult(TlsCheck.Unchecked, pin, st?.fingerprint)
        // The loopback test-mode exception (spec §5.4, [Loopback]): plain http to a test-mode server at a loopback
        // address never leaves the phone, and there is no TLS to check. Nothing to conclude, and nothing red.
        if (seen.tls == null && st.tls == TlsStatement.NONE && Loopback.isHost(hostOnly(seen.host))) {
            return TlsResult(TlsCheck.Unchecked, pin, st.fingerprint.ifEmpty { pin.fingerprint }.ifEmpty { null })
        }
        if (st.key.isNotEmpty() && st.key != pin.key) return TlsResult(TlsCheck.KeyChanged, pin, pin.fingerprint.ifEmpty { null })
        val fp = st.fingerprint.ifEmpty { pin.fingerprint }.ifEmpty { null }
        fun signed(text: String, sig: String?) = !sig.isNullOrEmpty() && runCatching { verify(pin.key, text, sig) }.getOrDefault(false)
        val host = hostOnly(st.host)
        val now = fresh ||
            (!seen.binding.isNullOrEmpty() && st.binding == seen.binding) ||
            (!seen.nonce.isNullOrEmpty() && st.nonce == seen.nonce && signed(st.nonceText(), st.nonceSig)) ||
            kotlin.math.abs(seen.now - st.time) <= MAX_SKEW
        if (!signed(st.signedText(), st.sig) || host.isEmpty() || host != hostOnly(seen.host) || !now) {
            return TlsResult(TlsCheck.Terminated, pin, fp)
        }
        val c = when (st.tls) {
            TlsStatement.AT_SERVER -> when {
                // The server ends only TLS 1.3 itself, and always binds it.
                seen.tls != TLS_13 || st.binding.isNullOrEmpty() -> TlsCheck.Terminated
                seen.binding.isNullOrEmpty() -> TlsCheck.Unchecked
                st.binding == seen.binding -> TlsCheck.EndToEnd
                else -> TlsCheck.Terminated
            }
            TlsStatement.AT_PROXY -> when {
                seen.tls == null || st.spki.isEmpty() || st.spki.any { it.isEmpty() } -> TlsCheck.Terminated
                seen.spki.isNullOrEmpty() -> TlsCheck.Unchecked
                seen.spki in st.spki -> TlsCheck.ProxyPin
                else -> TlsCheck.Terminated
            }
            // Test mode: fine over plain HTTP, but over TLS the server got plain HTTP from something in between.
            TlsStatement.NONE -> if (seen.tls == null) TlsCheck.Unchecked else TlsCheck.Terminated
            else -> TlsCheck.Terminated
        }
        return TlsResult(c, pin, st.fingerprint)
    }

    /** The TLS 1.3 protocol name, as OkHttp's `TlsVersion.javaName` gives it. */
    const val TLS_13 = "TLSv1.3"
}
