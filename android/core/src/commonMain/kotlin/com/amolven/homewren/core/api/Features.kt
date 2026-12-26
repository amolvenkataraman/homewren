package com.amolven.homewren.core.api

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// What a conversation supports, and which other network it reaches (spec §6.2 `tier` and `features`, §10.7).
//  - tier "hfcp": everyone is on this server or another HFCP server. Absent (older servers) means hfcp.
//  - tier "external": someone is reached through XMPP, Matrix or a bridge.
//  - features: what every party supports. Absent (a server older than the list) means what servers did before there
//    was one, so never the ones marked [Feature.listed]; names the app doesn't know are ignored.
// Every piece of UI for a feature asks `conv.has(Feature.X)` and is left out (not greyed) when it's false. A new
// feature is one more entry in [Feature] (and its label in the screens) plus a `has` check where its UI lives.
//
// Nothing here looks at which app a local person uses: only the server's tier, members' `network`/`bridged`, and
// the conversation's `bridges`.

/** The features the app knows, by their names on the wire, in the order the "Read more" list shows them. */
enum class Feature(val wire: String, /** Newer than the list itself: there only when it is listed. */ val listed: Boolean = false) {
    Reactions("reactions"),
    Replies("replies"),
    Edit("edit"),
    Delete("delete"),
    Read("read"),
    Pins("pins", listed = true),
    Ephemeral("ephemeral"),
    Files("files"),
    Polls("polls", listed = true),
    Calls("calls"),
    Lists("lists", listed = true),
    SharedHistory("shared_history"),
    Later("later", listed = true),
    Bots("bots"),
}

/** May this conversation show the UI for [f]? */
fun Conversation.has(f: Feature): Boolean = features?.contains(f.wire) ?: !f.listed

/**
 * Features your own server offers ([own], discovery's `features`) that this conversation lacks, in [Feature] order:
 * what the people or servers in it take away, not what your server never had (a server without calls doesn't make
 * every chat "missing" calls). A null [own] (older servers) means everything this app knows; without the
 * conversation's own list nothing is known to be missing.
 */
fun Conversation.missing(own: List<String>? = null): List<Feature> =
    if (features == null) emptyList() else Feature.entries.filter { (own == null || it.wire in own) && !has(it) }

/** Someone here is reached through another network (only what the server says; absent means hfcp). */
val Conversation.external: Boolean get() = tier == TIER_EXTERNAL

const val TIER_HFCP = "hfcp"
const val TIER_EXTERNAL = "external"

/** One other network a conversation reaches: `xmpp` as "XMPP", with its remote servers when it is federated. */
data class NetworkInfo(val net: String, val label: String, val servers: List<String>)

object Networks {
    private val names = mapOf(
        "hfcp" to "HFCP", "xmpp" to "XMPP", "matrix" to "Matrix", "whatsapp" to "WhatsApp", "signal" to "Signal",
        "telegram" to "Telegram", "sms" to "SMS", "irc" to "IRC", "discord" to "Discord", "slack" to "Slack", "email" to "Email",
        "tel" to "Phone",
    )

    /** A network's display name: "XMPP", "WhatsApp"; a bridge's own name for others. */
    fun label(net: String?, bridgeName: String? = null): String {
        val n = net.orEmpty().lowercase()
        names[n]?.let { return it }
        if (!bridgeName.isNullOrBlank()) return bridgeName
        if (n.isEmpty() || n == OTHER) return "Another network"
        return n.replaceFirstChar { it.uppercase() }
    }

    /** One short line: "XMPP · jabber.org", "WhatsApp", "XMPP, WhatsApp", "Another network". */
    fun summary(list: List<NetworkInfo>): String = when {
        list.isEmpty() -> "Another network"
        list.size > 1 -> list.joinToString(", ") { it.label }
        list[0].servers.isEmpty() -> list[0].label
        else -> list[0].label + " · " + list[0].servers[0] + if (list[0].servers.size > 1) " +${list[0].servers.size - 1}" else ""
    }

    const val OTHER = "other"
}

/**
 * The network [m] is reached through, or null for people on HFCP (local, or native HFCP federation). Read
 * defensively: `network`, then the bridged user's `bridged.net`, then the conversation's only bridge.
 */
fun Conversation.memberNetwork(m: Member): String? {
    val net = m.network?.lowercase().orEmpty()
    if (net.isNotEmpty()) return if (net == "hfcp") null else net
    m.bridged?.net?.takeIf { it.isNotBlank() }?.let { return it.lowercase() }
    if (m.kind == "bridged") return bridges.singleOrNull()?.net?.takeIf { it.isNotBlank() }?.lowercase() ?: Networks.OTHER
    return null
}

/**
 * The other networks this conversation reaches, from bridges and members, then (when nothing else says) messages'
 * `origin.net` in [origins]. Empty for HFCP chats.
 */
fun Conversation.networks(origins: List<String?> = emptyList()): List<NetworkInfo> {
    if (!external) return emptyList()
    val nets = LinkedHashMap<String, Pair<String, MutableList<String>>>()
    fun add(net: String, server: String? = null, name: String? = null) {
        val entry = nets.getOrPut(net) { Networks.label(net, name) to mutableListOf() }
        if (!server.isNullOrBlank() && server !in entry.second) entry.second += server
    }
    for (b in bridges) {
        if (b.net.isBlank()) continue
        val net = b.net.lowercase()
        add(net, name = b.name)
        b.servers.forEach { add(net, it.lowercase()) }
    }
    for (m in members) {
        val net = memberNetwork(m) ?: continue
        // XMPP addresses are user@server; Matrix IDs are @user:server.
        val server = when (net) {
            "xmpp" -> m.addr.substringAfterLast('@', "").lowercase()
            "matrix" -> m.bridged?.remote?.takeIf { it.startsWith("@") && ':' in it }?.substringAfter(':')?.lowercase()
                ?: m.addr.takeIf { Bridges.isBridgedAddr(it) }?.substringAfter('/')?.substringAfter(':', "")?.substringBefore('@')?.lowercase()?.ifEmpty { null }
            else -> null
        }
        add(net, server)
    }
    if (nets.isEmpty()) origins.filterNotNull().filter { it.isNotBlank() }.forEach { add(it.lowercase()) }
    // "Another network" only when nothing better is known.
    if (nets.size > 1) nets.remove(Networks.OTHER)
    return nets.map { (net, v) -> NetworkInfo(net, v.first, v.second.toList()) }
}

/** A bridged message's network (`origin.net`, §10.4), or null. */
fun Message.originNet(): String? = ((origin as? JsonObject)?.get("net") as? JsonPrimitive)?.takeIf { it.isString }?.content
