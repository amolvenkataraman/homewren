package com.amolven.homewren.core.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

// Reach, contact rules, requests and choosing the protocol (spec §6.10). Shapes and pure helpers; the calls are in
// HfcpApi, the pending requests in ChatStore. Web: lib/reach.ts.

/** One way to reach an address (`GET /lookup`). */
@Serializable
data class LookupOption(
    /** `hfcp`, `xmpp`, later `matrix`. */
    val network: String,
    /** What to send to start the chat: the plain address for HFCP, `xmpp:…` for XMPP (§3.2). */
    val addr: String,
    /** `local`, `paired`, `open`, or `bridge` for `net/…` (§10.5). */
    val trust: String = "open",
    /** The lock a chat this way gets (§5.4): `local`, `secure`, `platform`, `middleman`, `compromised`. */
    val level: String = "platform",
    val available: Boolean = false,
    val preferred: Boolean = false,
    @SerialName("display_name") val displayName: String? = null,
    /** One sentence apps can show: why it works, or why it doesn't. */
    val why: String? = null,
    /**
     * Why it can't be used: `reach.denied`, `not_hfcp`, `not_found`, `federation.unpaired`, `federation.unavailable`,
     * `paired`…; for `net/…`, `bridge.none`, `bridge.pending` or `bridge.offline` (§10.5).
     */
    val code: String? = null,
    /** For `net/…` (`trust: bridge`): the person's own bridge for that network (§10.5). */
    val bridge: LookupBridge? = null,
)

@Serializable
data class LookupResult(val addr: String, val options: List<LookupOption> = emptyList())

/** What happens to someone you don't know who writes first (§6.10). */
object Strangers {
    const val REQUESTS = "requests"
    const val REFUSE = "refuse"
    const val ALLOW = "allow"

    /** The values a network accepts: HFCP and XMPP hold or refuse; bridge networks let in or refuse. */
    fun choices(network: String): List<String> =
        if (network == "hfcp" || network == "xmpp") listOf(REQUESTS, REFUSE) else listOf(ALLOW, REFUSE)

    fun label(value: String): String = when (value) {
        REQUESTS -> "Ask me first (Requests)"
        REFUSE -> "Don't let them reach me"
        ALLOW -> "Let them message me"
        else -> value
    }
}

/** An account's reach, set by an admin (§6.10). */
object Reaches {
    const val LOCAL = "local"
    const val VERIFIED = "verified"
    const val SERVERS = "servers"
    const val OPEN = "open"
    val all = listOf(LOCAL, VERIFIED, SERVERS, OPEN)

    fun label(value: String?): String = when (value) {
        LOCAL -> "People on this server only"
        VERIFIED -> "People here and on paired servers"
        SERVERS -> "People here and on other servers, no bridges"
        else -> "Everyone, bridged networks too"
    }

    /** Whether going from [from] to [to] narrows it (the account then leaves chats outside it). */
    fun lowers(from: String?, to: String): Boolean = all.indexOf(to) < all.indexOf(from ?: OPEN)
}

@Serializable
data class NetworkRule(
    val network: String,
    val label: String = "",
    val bridge: String? = null,
    val strangers: String = Strangers.REQUESTS,
    val contacts: Boolean = true,
    /** HFCP only: people on paired servers get through. */
    val paired: Boolean? = null,
    /** Inside the account's reach; rules outside it change nothing. */
    val reachable: Boolean = true,
)

@Serializable
data class AllowEntry(val network: String, val match: String, @SerialName("created_at") val createdAt: String = "")

/** `GET /me/contact-rules`. */
@Serializable
data class ContactRules(
    val reach: String = Reaches.OPEN,
    val networks: List<NetworkRule> = emptyList(),
    val allow: List<AllowEntry> = emptyList(),
)

@Serializable
data class RequestFrom(
    val addr: String,
    @SerialName("display_name") val displayName: String = "",
    val network: String? = null,
    val trust: String? = null,
)

@Serializable
data class RequestPreview(val id: String = "", val n: Long = 0, val from: String = "", val text: String = "", val at: String = "")

/** One pending request (`GET /requests`). */
@Serializable
data class RequestInfo(
    val conv: Conversation,
    val from: RequestFrom,
    val at: String = "",
    val count: Int = 0,
    val preview: List<RequestPreview> = emptyList(),
)

/** `GET /admin/users` (§6.8). [left]: conversations a lowered reach made the account leave (PATCH answers). */
@Serializable
data class AdminUser(
    val id: String = "",
    val addr: String,
    @SerialName("display_name") val displayName: String = "",
    val admin: Boolean = false,
    val disabled: Boolean = false,
    val reach: String? = null,
    /** What the account may not do (§6.15). */
    val limits: AccountLimits? = null,
    val left: List<LeftConv> = emptyList(),
    /** `person` or `bot`; the server lists no bridge users or bridged people here. */
    val kind: String = "person",
)

/** `request.removed` (user-scoped, §8). */
@Serializable
data class RequestRemoved(val conv: String? = null, val accepted: Boolean = false)

@Serializable
data class LeftConv(val id: String, val title: String? = null)

/** The protocol picker's states (the mobile design's nc-proto-* screens). */
enum class PickState { Lookup, Choose, Single, Paired, None, Error }

/** Pure helpers for addresses on other networks and the picker (web: lib/reach.ts). */
object Reaching {
    private val scheme = Regex("^(xmpp|hfcp):", RegexOption.IGNORE_CASE)
    private val remote = Regex("^([a-z0-9._+-]+)@([a-z0-9-]+(\\.[a-z0-9-]+)+)$")

    /** An address as people read it: without a network scheme (`xmpp:bob@x` → `bob@x`). */
    fun displayAddr(addr: String?): String = (addr ?: "").replace(scheme, "")

    /** The network an address names: its scheme, `hfcp` for a plain qualified address, `local` for a username. */
    fun networkOf(addr: String?, member: Member? = null): String {
        member?.bridged?.net?.let { return it.lowercase() }
        member?.network?.let { return it.lowercase() }
        val a = (addr ?: "").trim().lowercase()
        scheme.find(a)?.let { return it.groupValues[1] }
        return if ('@' in a) "hfcp" else "local"
    }

    /** Whether typed text is an address on another server (worth a lookup) rather than a name to search for. */
    fun looksRemote(q: String, ownDomain: String?): Boolean {
        val m = remote.matchEntire(displayAddr(q.trim().lowercase())) ?: return false
        return ownDomain == null || m.groupValues[2] != ownDomain.lowercase()
    }

    /** The option to preselect: the preferred one, else the first available. */
    fun defaultOption(options: List<LookupOption>?): LookupOption? {
        val ok = options.orEmpty().filter { it.available }
        return ok.firstOrNull { it.preferred } ?: ok.firstOrNull()
    }

    fun pickState(result: LookupResult?, loading: Boolean, failed: Boolean = false): PickState {
        if (loading) return PickState.Lookup
        if (failed || result == null) return PickState.Error
        val ok = result.options.filter { it.available }
        if (ok.isEmpty()) {
            val down = result.options.any { it.code == "federation.unavailable" }
            return if (down && result.options.all { it.code == "federation.unavailable" || it.code == "xmpp.off" }) PickState.Error else PickState.None
        }
        if (ok.size > 1) return PickState.Choose
        return if (ok[0].network == "hfcp" && ok[0].trust == "paired") PickState.Paired else PickState.Single
    }

    /** The address to start a chat with over [network] (§3.2): plain for HFCP, `xmpp:` for XMPP. */
    fun addrFor(address: String, network: String): String {
        val a = displayAddr(address.trim())
        return if (network == "hfcp") a else "$network:$a"
    }

    /** One line for a request in a list: "Dave: hello there". */
    fun requestLine(r: RequestInfo): String {
        val who = r.from.displayName.ifBlank { displayAddr(r.from.addr) }
        r.preview.firstOrNull { it.text.isNotBlank() }?.let { return "$who: ${it.text.trim().replace(Regex("\\s+"), " ")}" }
        if (r.count > 0) return "$who sent ${if (r.count == 1) "a message" else "${r.count} messages"}"
        return if (r.conv.type == "group") "$who added you to ${r.conv.title ?: "a group"}" else "$who wants to chat"
    }
}
