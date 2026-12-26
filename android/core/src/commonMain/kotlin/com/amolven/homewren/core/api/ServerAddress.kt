package com.amolven.homewren.core.api

import com.amolven.homewren.core.net.Urls

/**
 * Where an HFCP server is, as the person typed it, reduced to an origin (`https://chat.home.example:8443`).
 * Without a scheme the address means https: the app never falls back to plain http on its own (§4). Plain http is
 * accepted only when typed out, for a test server.
 */
data class ServerAddress(val origin: String) {
    val plainHttp: Boolean get() = origin.startsWith("http://")

    /** Host and port as shown to people: `chat.home.example:8443`. */
    val host: String get() = origin.substringAfter("://")

    val discoveryUrl: String get() = "$origin/.well-known/hfcp"

    companion object {
        /** The origin for what someone typed, or null when it can't be one. */
        fun parse(input: String): ServerAddress? {
            var s = input.trim()
            if (s.isEmpty() || s.any { it.isWhitespace() }) return null
            if (!Regex("^[a-zA-Z][a-zA-Z0-9+.-]*://").containsMatchIn(s)) s = "https://$s"
            val url = Urls.parse(s) ?: return null
            val scheme = url.scheme
            if (scheme != "https" && scheme != "http") return null
            val host = url.host
            if (host.isEmpty() || host.startsWith(".") || host.endsWith(".")) return null
            if (url.hasUserInfo || !url.hierarchical) return null
            val port = when (url.explicitPort) {
                null -> ""
                443 -> if (scheme == "https") "" else ":443"
                80 -> if (scheme == "http") "" else ":80"
                else -> ":${url.explicitPort}"
            }
            val shownHost = if (':' in host && !host.startsWith("[")) "[$host]" else host
            return ServerAddress("$scheme://$shownHost$port")
        }

        /** The WebSocket URL for an API base: http becomes ws, https becomes wss, plus `/ws` (§4). */
        fun webSocketUrl(api: String): String = api.trimEnd('/').replaceFirst(Regex("^http", RegexOption.IGNORE_CASE), "ws") + "/ws"
    }
}
