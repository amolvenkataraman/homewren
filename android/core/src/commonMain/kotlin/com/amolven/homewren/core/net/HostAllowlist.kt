package com.amolven.homewren.core.net

import kotlin.concurrent.Volatile
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.io.IOException

/**
 * Where the app may connect: "a secure channel, not a wiretap". Every HTTP request and WebSocket (the API, images,
 * calls' signalling on the API's WebSocket) and every ICE server handed to WebRTC is checked against this, and anything else is refused.
 *
 * - Before sign-in: only the host the person typed (any port: discovery may name the API on another one).
 * - Signed in: the server's origins (the typed address and discovery's `api`; scheme, host and port, with `ws`
 *   counted as `http` and `wss` as `https`), plus the media server's host from the `media.url` the signed-in server
 *   returned for calls (Calls profile v1 only, withdrawn; v2 servers carry calls' media themselves and name none).
 * - Signed out: nothing.
 *
 * ICE servers (`stun:`/`turn:`) may only be on the server's or the media server's host.
 *
 * On top of that, any host the third-party list refuses ([refused], spec §5.4: big tech, public STUN/TURN, hosted
 * media…) is refused even when the rules above would allow it: a request ([allows], [check]), a media server
 * ([allowMedia]) or an ICE server ([allowsIce]). Hosts the list only warns about (tunnels, cloud hosting) are allowed
 * here when they are the server's or its media server's; the app tells the person instead ([ThirdPartyWarnings]).
 *
 * Reads are lock-free (one immutable snapshot behind a volatile reference); changes are rare and replace it.
 */
class HostAllowlist(private val refused: ThirdPartyList = ThirdPartyList.app) {
    private data class Origin(val secure: Boolean, val host: String, val port: Int)

    private data class Rules(
        val typedHosts: Set<String> = emptySet(),
        val origins: Set<Origin> = emptySet(),
        val mediaHosts: Set<String> = emptySet(),
        /** The media servers as named (scheme://host:port), for the security lock: `ws:` is not encrypted. */
        val mediaUrls: Set<String> = emptySet(),
    ) {
        val iceHosts: Set<String> get() = origins.map { it.host }.toSet() + mediaHosts + typedHosts
    }

    @Volatile
    private var rules = Rules()
        set(value) {
            field = value
            _changes.value++
        }

    private val _changes = MutableStateFlow(0)

    /** Bumps whenever what is allowed changes (sign-in, a new media server): for the security lock to recompute. */
    val changes: StateFlow<Int> get() = _changes

    /** The media servers the signed-in server has named so far, as scheme://host:port. */
    val mediaUrls: Set<String> get() = rules.mediaUrls

    /** Signing in: only [typed]'s host until there is a session. */
    fun beforeSignIn(typed: String) {
        val host = Urls.parse(typed)?.host?.takeIf { it.isNotEmpty() }
        rules = Rules(typedHosts = setOfNotNull(host))
    }

    /** The media servers' hosts the signed-in server has named so far. */
    val mediaHosts: Set<String> get() = rules.mediaHosts

    /** Signed in to the server at [origins] (the typed origin and discovery's `api`). Media hosts already allowed stay. */
    fun signedIn(vararg origins: String) {
        val parsed = origins.mapNotNull(::origin).toSet()
        val keep = rules.origins == parsed
        rules = Rules(
            origins = parsed,
            mediaHosts = rules.mediaHosts.takeIf { keep }.orEmpty(),
            mediaUrls = rules.mediaUrls.takeIf { keep }.orEmpty(),
        )
    }

    /**
     * The signed-in server named [url] as its media server (a call's `media.url`). Only allowed while signed in:
     * nothing before sign-in may widen the list.
     */
    fun allowMedia(url: String): Boolean {
        val current = rules
        if (current.origins.isEmpty()) return false
        val host = Urls.parse(url)?.host?.takeIf { it.isNotEmpty() } ?: return false
        if (refused.refusing(host) != null) return false
        val named = redact(url)
        if (host !in current.mediaHosts || named !in current.mediaUrls) {
            rules = current.copy(mediaHosts = current.mediaHosts + host, mediaUrls = current.mediaUrls + named)
        }
        return true
    }

    /**
     * The signed-in session is over: its server and media hosts are no longer allowed. A sign-in that has started
     * since ([beforeSignIn]) keeps its typed host. (Signing out uses this once its goodbye to the server is sent.)
     */
    fun endSession() {
        if (rules.origins.isNotEmpty()) rules = Rules()
    }

    /** Signed out: nothing may be contacted. */
    fun clear() {
        rules = Rules()
    }

    /** Whether the app may open [url] (http, https, ws or wss). */
    fun allows(url: String): Boolean = runCatching { check(url) }.isSuccess

    /**
     * Throws unless the app may open [url]: [ThirdPartyHostException] for a listed host, [ForeignHostException] for
     * any other host that isn't the server's or its media server's.
     */
    fun check(url: String) {
        val u = Urls.parse(url)
        if (u != null && u.host.isNotEmpty()) refused.refusing(u.host)?.let { throw ThirdPartyHostException(url, it) }
        if (!permits(u)) throw ForeignHostException(url)
    }

    private fun permits(u: Urls.Parsed?): Boolean {
        if (u == null) return false
        if (!u.hierarchical || u.host.isEmpty()) return false
        val secure = when (u.scheme) {
            "https", "wss" -> true
            "http", "ws" -> false
            else -> return false
        }
        val r = rules
        return u.host in r.typedHosts || u.host in r.mediaHosts || Origin(secure, u.host, u.port) in r.origins
    }

    /** Whether WebRTC may use the ICE server at [uri] (`stun:host:port`, `turn:host:port?transport=udp`). */
    fun allowsIce(uri: String): Boolean {
        val u = Urls.parse(uri) ?: return false
        if (u.scheme !in setOf("stun", "stuns", "turn", "turns") || u.host.isEmpty()) return false
        if (refused.refusing(u.host) != null) return false
        return u.host in rules.iceHosts
    }

    /** For logs: what is allowed right now. */
    override fun toString(): String = rules.let { r ->
        "HostAllowlist(typed=${r.typedHosts}, origins=${r.origins.map { "${if (it.secure) "https" else "http"}://${it.host}:${it.port}" }}, media=${r.mediaHosts})"
    }

    private fun origin(url: String): Origin? {
        val u = Urls.parse(url) ?: return null
        if (u.host.isEmpty()) return null
        val secure = when (u.scheme) {
            "https", "wss" -> true
            "http", "ws" -> false
            else -> return null
        }
        return Origin(secure, u.host, u.port)
    }

    companion object {
        /** The app's one list: the HTTP client, the image loader and the ICE guard all consult it. */
        val app = HostAllowlist()
    }
}

/** A request to a host that isn't on the [HostAllowlist]: refused before it leaves the phone. */
open class ForeignHostException(val url: String, message: String = "Refused to contact ${redact(url)}: not this app's server.") :
    IOException(message)

/** Scheme, host and port only: a refused URL can carry a signed query string. */
fun redact(url: String): String = Urls.parse(url)?.let { "${it.scheme}://${it.host}${it.explicitPort?.let { p -> ":$p" } ?: ""}" } ?: "an invalid address"
