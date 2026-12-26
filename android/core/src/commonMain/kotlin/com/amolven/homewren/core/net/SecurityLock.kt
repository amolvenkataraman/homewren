package com.amolven.homewren.core.net

import com.amolven.homewren.core.thisDevice
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.ThirdPartyWarning

/**
 * The security lock (spec §5.4): one of three states, shown wherever someone is signed in. The colour is never the
 * only signal; each state has its own lock shape and label.
 */
enum class LockState(val label: String) {
    /** Closed lock: encrypted to the person's own server and media server, nobody else in the path. */
    Secure("Secure"),

    /**
     * Lock with a warning mark: a provider that keeps TLS end to end (a tunnel such as Tailscale, a cloud machine) or
     * a certificate authority installed on this phone.
     */
    ThirdParty("Third party in the path"),

    /**
     * Open lock: not encrypted (a test-mode server), a refused third party, or a provider that terminates TLS
     * (Cloudflare, ngrok HTTP, a CDN, app hosting). The last is allowed (the operator chose it) but can read every
     * message.
     */
    NotSecure("Not secure"),
}

/** One machine the app talks to, as the lock's sheet lists it. [role] is `server`, `api` or `media`. */
data class LockParty(
    val role: String,
    val host: String,
    /** TLS (https/wss). False for http/ws: only a test-mode server, and only the debug build. */
    val encrypted: Boolean,
    /** Its certificate chains to a CA someone installed on this phone (not one the phone shipped with). */
    val userCa: Boolean = false,
    /**
     * Plain http to a loopback address of a server in test mode ([Loopback.testModeWaived]): shown like an encrypted
     * party, as the test-mode display exception says.
     */
    val loopback: Boolean = false,
) {
    /** Counts as encrypted for the lock: TLS, or the loopback test-mode exception. */
    val secure: Boolean get() = encrypted || loopback
}

/** Everything the lock shows: its state, each party in the path, and why. */
data class SecurityReport(
    val state: LockState,
    val parties: List<LockParty>,
    val warnings: List<ThirdPartyWarning>,
    /** Why the lock is red, technically: plain http, a refused host, the server's or the app's refusal. */
    val problems: List<String>,
    /** Red because of an untrusted third party: the host to name. */
    val refusedHost: String? = null,
    /** Red because something isn't encrypted: the host to name. */
    val unencryptedHost: String? = null,
    /** Red because providers in the path terminate TLS and can read every message (allowed, the operator's choice). */
    val decrypting: List<ThirdPartyWarning> = emptyList(),
    /** What the app's own TLS check found (`GET /tls-binding`), or null when it hasn't run. */
    val tls: TlsResult? = null,
    /** The loopback test-mode exception applies ([Loopback.testModeWaived]): no test-mode banner, no test-mode red. */
    val testModeWaived: Boolean = false,
) {
    /** Red because the phone's own check caught a decrypting middlebox (or a substituted server key). */
    val tlsBroken: Boolean get() = tls?.check == TlsCheck.Terminated || tls?.check == TlsCheck.KeyChanged

    /** Amber because the phone's own check couldn't run: the server's statement was blocked or broken on the way. */
    val tlsBlocked: Boolean get() = tls?.blocked == true && tls.check == TlsCheck.Unchecked
}

object SecurityLock {
    /**
     * The lock for a session signed in at [origin] (the typed address) with discovery's [api], the media servers named
     * so far ([mediaUrls], plus discovery's `calls.media_url`), the hosts whose certificate chains to a user-installed
     * CA ([userCaHosts]) and a refusal on screen ([refusal]).
     *
     * - Red: anything not encrypted (http, ws, or a server that says it is in test mode), a refused third-party host,
     *   or a refusal (ours or the server's `transport.third_party`). Also, though allowed, any warning whose provider
     *   decrypts (a TLS-terminating tunnel, CDN or host, or a proxy the server detected), and the app's own TLS check
     *   ([tls]) finding TLS terminated before the server or the statement not signed by the pinned key.
     * - Amber: any other warning ([ThirdPartyWarnings]: a tunnel or cloud host that keeps TLS end to end), or a
     *   certificate from a CA installed on the phone. Such a CA can mint a certificate for any name, so whoever
     *   controls it could read the traffic; that is someone besides the server in the path. Also amber: the TLS check
     *   was blocked ([TlsResult.blocked]), so nothing says there isn't someone.
     * - Green otherwise.
     *
     * The loopback test-mode exception ([Loopback.testModeWaived]): a test-mode server reached at a loopback address
     * (`http://localhost:8080` through `adb reverse`) loses only the test-mode penalty: its plain-http parties on
     * loopback, the server's own test-mode notice and the TLS check (there is no TLS to check). Everything else above
     * still counts.
     *
     * A TLS check that vouches ([TlsResult.vouches]: the bindings match, against a key the person verified) proves
     * this connection reaches the server unopened, so a provider listed as decrypting (an ngrok TLS endpoint on an
     * ngrok.app name, a load balancer in passthrough mode) is only amber for it.
     */
    fun of(
        origin: String?,
        api: String?,
        discovery: Discovery?,
        mediaUrls: Collection<String> = emptyList(),
        userCaHosts: Set<String> = emptySet(),
        refusal: String? = null,
        list: ThirdPartyList = ThirdPartyList.app,
        /** Whether [refusal] is about a third party (`transport.third_party`) rather than encryption. */
        refusalThirdParty: Boolean = true,
        /** The app's own TLS check for the server (null: not run). */
        tls: TlsResult? = null,
        /**
         * [tls] is about one of the server's local addresses (§4.1). It then says nothing about who is in front of
         * the public one, so it can't soften the warnings: others' messages still pass there.
         */
        local: Boolean = false,
        /** Warnings about the address in use ([ThirdPartyWarnings.via]). */
        extra: List<ThirdPartyWarning> = emptyList(),
    ): SecurityReport {
        val parties = mutableListOf<LockParty>()
        fun add(role: String, url: String?) {
            val u = url?.let(Urls::parse)?.takeIf { it.host.isNotEmpty() } ?: return
            if (parties.any { it.host == u.host && (it.role == role || role == "api") }) {
                // The API usually lives on the server's own origin; list it once, but a plain-http API still counts.
                if (u.scheme == "http" || u.scheme == "ws") {
                    val i = parties.indexOfFirst { it.host == u.host }
                    parties[i] = parties[i].copy(encrypted = false)
                }
                return
            }
            parties += LockParty(role, u.host, encrypted = u.scheme == "https" || u.scheme == "wss", userCa = u.host in userCaHosts)
        }
        add("server", origin)
        add("api", api)
        (mediaUrls + listOfNotNull(discovery?.calls?.mediaUrl)).forEach { add("media", it) }
        // Calls profile v2 (§6.9): the server itself carries calls' media (DTLS-SRTP keyed over its TLS).
        if (discovery?.has("calls") == true && (discovery.calls?.v ?: 1) >= 2) add("media", origin)
        // The loopback test-mode exception: plain http that never leaves the device shows like TLS.
        val waived = Loopback.testModeWaived(origin, discovery, api)
        if (waived) {
            for (i in parties.indices) {
                if (!parties[i].encrypted && Loopback.isHost(parties[i].host)) parties[i] = parties[i].copy(loopback = true)
            }
        }

        val problems = mutableListOf<String>()
        if (refusal != null) problems += refusal
        parties.filter { !it.secure }.forEach { p ->
            problems += when (p.role) {
                "media" -> "Calls signal to ${p.host} without encryption."
                else -> "${p.host} is reached without encryption (test mode)."
            }
        }
        if (discovery?.insecure == true && !waived && parties.all { it.encrypted }) problems += "The server says it is running in test mode, without encryption."
        parties.forEach { p ->
            list.refusing(p.host)?.let { e -> problems += "${p.host} is a third party's host (${Providers.name(e.host)}, ${e.category})." }
        }

        val serverHost = parties.firstOrNull()?.host ?: "your server"
        // Over loopback http there is no TLS to check: whatever the check concluded, it can't make the lock red.
        val checked = if (tls != null && waived && parties.firstOrNull()?.loopback == true) {
            val broken = tls.check == TlsCheck.Terminated || tls.check == TlsCheck.KeyChanged
            tls.copy(check = if (broken) TlsCheck.Unchecked else tls.check, blocked = false)
        } else {
            tls
        }
        when (checked?.check) {
            TlsCheck.Terminated -> problems += "TLS ends before $serverHost: something between this $thisDevice and your server decrypts the connection."
            TlsCheck.KeyChanged -> problems += "The statement from $serverHost isn't signed by the server key this $thisDevice pinned. Someone may be in between, or the server has a new key."
            else -> {}
        }
        val warnings = (ThirdPartyWarnings.of(origin, api, discovery, mediaUrls, list) + extra).map { w ->
            if (!local && w.decrypts && checked?.vouches == true && (w.about == "server" || w.about == "proxy")) {
                w.copy(level = com.amolven.homewren.core.api.HostCategory.MIDDLEMAN, why = "This $thisDevice checked that TLS reaches your server unopened. " + w.why)
            } else {
                w
            }
        }
        val decrypting = warnings.filter { it.decrypts }
        val state = when {
            problems.isNotEmpty() || decrypting.isNotEmpty() -> LockState.NotSecure
            warnings.isNotEmpty() || parties.any { it.userCa } || (checked?.blocked == true && checked.check == TlsCheck.Unchecked) -> LockState.ThirdParty
            else -> LockState.Secure
        }
        val refusedHost = parties.firstOrNull { list.refusing(it.host) != null }?.host
            ?: parties.firstOrNull()?.host?.takeIf { refusal != null && refusalThirdParty }
        val unencryptedHost = parties.firstOrNull { !it.secure }?.host
            ?: parties.firstOrNull()?.host?.takeIf { (refusal != null && !refusalThirdParty) || (discovery?.insecure == true && !waived) }
        return SecurityReport(state, parties, warnings, problems.distinct(), refusedHost, unencryptedHost, decrypting, checked, waived)
    }
}
