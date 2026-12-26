package com.amolven.homewren.core.net

/**
 * Just enough URL parsing for the app's own checks, in common Kotlin: the server address someone typed, the host
 * of every request (the allowlist), and the host in a STUN/TURN URI (`turn:media.home.example:3478?transport=udp`).
 */
object Urls {
    data class Parsed(
        /** Lowercase. */
        val scheme: String,
        /** Lowercase; an IPv6 literal without its brackets. Empty when there is none. */
        val host: String,
        /** The port written in the URL, or null. */
        val explicitPort: Int?,
        val hasUserInfo: Boolean,
        /** `scheme://authority…` rather than `scheme:opaque` (as STUN/TURN URIs are). */
        val hierarchical: Boolean,
    ) {
        /** The port in use: the written one, else the scheme's default; -1 when the scheme has none. */
        val port: Int get() = explicitPort ?: defaultPort(scheme)
    }

    private val schemePattern = Regex("^([a-zA-Z][a-zA-Z0-9+.-]*):")
    private val hostPattern = Regex("^[a-zA-Z0-9.-]+$")
    private val ipv6Pattern = Regex("^[0-9a-fA-F:.]+(%[0-9a-zA-Z._~-]+)?$")

    fun defaultPort(scheme: String): Int = when (scheme) {
        "http", "ws" -> 80
        "https", "wss" -> 443
        "stun", "turn" -> 3478
        "stuns", "turns" -> 5349
        else -> -1
    }

    /** The scheme of [url], lowercase, or null when it has none. */
    fun scheme(url: String): String? = schemePattern.find(url)?.groupValues?.get(1)?.lowercase()

    /** Parses `scheme://[user@]host[:port][/path][?query][#fragment]` or `scheme:host[:port][?query]`; null if it isn't one. */
    fun parse(url: String): Parsed? {
        if (url.any { it.isWhitespace() || it.code < 0x20 }) return null
        val scheme = scheme(url) ?: return null
        var rest = url.substring(scheme.length + 1)
        val hierarchical = rest.startsWith("//")
        if (hierarchical) rest = rest.substring(2)
        val authority = rest.substringBefore('/').substringBefore('?').substringBefore('#')
        if (!hierarchical && authority.isEmpty()) return null
        val userInfo = authority.contains('@')
        val hostPort = authority.substringAfterLast('@')
        val host: String
        val portText: String?
        if (hostPort.startsWith("[")) {
            val close = hostPort.indexOf(']')
            if (close < 0) return null
            host = hostPort.substring(1, close)
            if (!ipv6Pattern.matches(host)) return null
            val after = hostPort.substring(close + 1)
            portText = when {
                after.isEmpty() -> null
                after.startsWith(":") -> after.substring(1)
                else -> return null
            }
        } else {
            host = hostPort.substringBefore(':')
            portText = if (':' in hostPort) hostPort.substringAfter(':') else null
            if (host.isNotEmpty() && !hostPattern.matches(host)) return null
        }
        val port = when {
            portText.isNullOrEmpty() -> null
            portText.all { it.isDigit() } && portText.length <= 5 -> portText.toInt().takeIf { it in 0..65535 } ?: return null
            else -> return null
        }
        return Parsed(scheme, host.lowercase(), port, userInfo, hierarchical)
    }
}
