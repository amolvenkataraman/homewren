package com.amolven.homewren.core.net

import com.amolven.homewren.core.api.Discovery

/**
 * The loopback test-mode display exception (spec §5.4, decided 2026-12-15): a server in test mode (plain http,
 * `-insecure-plaintext-for-testing`, announced as discovery `insecure`) reached at a loopback address shows as a
 * normal secure connection, so the rest of the app can be tested without the red test-mode treatment in the way.
 * Loopback traffic never leaves the device (on a phone, `adb reverse` carries it over the USB cable to the laptop),
 * which is also why browsers treat localhost as a secure context. It is a testing aid, not a security claim: the
 * server still needs its test-mode flag, the release build still refuses http, and every other reason the lock
 * drops (third parties, refusals, federation, bridges, conversation levels) still applies.
 *
 * Loopback means exactly, after parsing the URL: `localhost`, `127.0.0.0/8` written as a dotted quad, and `::1`
 * (`[::1]` in a URL, in any IPv6 spelling). Not `*.localhost` (a resolver may send it to DNS), not `0.0.0.0`, not a
 * name that merely starts with one (`localhost.evil.com`, `127.0.0.1.nip.io`), and never a URL with userinfo.
 */
object Loopback {
    private val ipv4 = Regex("^(\\d{1,3})\\.(\\d{1,3})\\.(\\d{1,3})\\.(\\d{1,3})$")

    /** Whether [host] (as [Urls.parse] gives it: lowercase, an IPv6 literal without brackets) is a loopback address. */
    fun isHost(host: String): Boolean {
        val h = host.lowercase().let { if (it.startsWith("[") && it.endsWith("]")) it.substring(1, it.length - 1) else it }
        if (h == "localhost") return true
        ipv4.matchEntire(h)?.let { m ->
            val octets = m.groupValues.drop(1)
            if (octets.any { it.length > 1 && it.startsWith("0") }) return false // octal-looking: not a plain dotted quad
            val n = octets.map { it.toInt() }
            return n.all { it in 0..255 } && n[0] == 127
        }
        return isIpv6Loopback(h)
    }

    /** `::1` in any spelling (`0:0:0:0:0:0:0:1`, `::0:1`); no zone, no embedded IPv4. */
    private fun isIpv6Loopback(h: String): Boolean {
        if (':' !in h || h.any { !(it.isDigit() || it in 'a'..'f' || it == ':') }) return false
        val parts = h.split("::")
        if (parts.size > 2) return false
        fun groups(s: String): List<String>? = if (s.isEmpty()) emptyList() else s.split(':').takeIf { g -> g.all { it.length in 1..4 } }
        val head = groups(parts[0]) ?: return false
        val tail = if (parts.size == 2) groups(parts[1]) ?: return false else emptyList()
        val full = if (parts.size == 2) {
            if (head.size + tail.size > 7) return false
            head + List(8 - head.size - tail.size) { "0" } + tail
        } else {
            head.takeIf { it.size == 8 } ?: return false
        }
        val values = full.map { it.toInt(16) }
        return values.dropLast(1).all { it == 0 } && values.last() == 1
    }

    /** Whether [url] names a loopback host. A URL with userinfo (`user@localhost@evil`) never does. */
    fun isUrl(url: String?): Boolean {
        val u = url?.let(Urls::parse) ?: return false
        return u.hierarchical && !u.hasUserInfo && u.host.isNotEmpty() && isHost(u.host)
    }

    /**
     * Whether the test-mode treatment (red lock, banner, "not encrypted") is waived for a session at [origin]: the
     * server announces test mode and is reached at a loopback address, and so is its API unless that is https.
     */
    fun testModeWaived(origin: String?, discovery: Discovery?, api: String? = discovery?.api): Boolean {
        if (discovery?.insecure != true || !isUrl(origin)) return false
        val a = api?.takeIf { it.isNotBlank() } ?: return true
        // A relative api lives on the origin.
        if (Urls.scheme(a) == null) return true
        return isUrl(a) || Urls.parse(a)?.scheme == "https"
    }
}
