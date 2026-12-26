package com.amolven.homewren.core.state

import com.amolven.homewren.core.api.Bridges

/**
 * Comparing addresses (§3.2). A server sends bare addresses (`alice`) outside conversations and in local ones, and
 * qualified ones (`alice@home.example`) in federated ones, so the same person can arrive in either form. Clients
 * compare canonical forms: a bare address gets `@` and the server's domain from discovery; on a server without a
 * domain the bare form is canonical.
 */
class Addresses(domain: String?) {
    private val domain: String? = domain?.trim()?.lowercase()?.takeIf { it.isNotEmpty() }

    fun canon(addr: String?): String {
        if (addr.isNullOrBlank()) return ""
        val a = addr.trim().lowercase()
        // A bridged address's id may hold an `@` of its own (§3.2): only our own domain after the last one qualifies it.
        if (Bridges.isBridgedAddr(a)) {
            val bare = Bridges.stripDomain(a, domain)
            return if (domain != null) "$bare@$domain" else bare
        }
        if ('@' in a) return a
        return if (domain != null) "$a@$domain" else a
    }

    fun same(a: String?, b: String?): Boolean = !a.isNullOrBlank() && !b.isNullOrBlank() && canon(a) == canon(b)

    companion object {
        /** `alice@home.example` → `alice`; an XMPP contact's `xmpp:bob@x` → `bob` (§3.2). */
        fun localpart(addr: String): String =
            if (Bridges.isBridgedAddr(addr)) addr.substringAfter('/').substringBefore('@') else addr.substringBefore('@').substringAfter(':')
    }
}
