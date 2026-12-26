package com.amolven.homewren.core.api

import com.amolven.homewren.core.net.ConvLevel
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

// One bridge per person (spec §3.2, §6.10, §10.1, §10.5). Shapes and pure helpers; the calls are in HfcpApi.
// Web: lib/bridges.ts (same behaviour, same words).
//   - `net/…` typed in New chat: parsing, the hints, the lookup row, the progress line and the errors of opening;
//   - addresses: `net/id` for bridged people, `*net/owner` for a bridge's own user, always one URL path segment;
//   - Settings › Bridges: status, lock, presets, the run command;
//   - adding household members to a portal (owner only, when it relays them).

/** A host a bridge reaches, as the server classified it (§5.4); all null for an unlisted host. */
@Serializable
data class ReachedHost(
    val host: String,
    val category: String? = null,
    /** `refuse` or `warn`. */
    val action: String? = null,
    /** `middleman` or `compromised`. */
    val level: String? = null,
)

/** A component bridge's XMPP side (§14.13). */
@Serializable
data class BridgeComponent(val domain: String = "", val connected: Boolean = false)

/** A Bridge object (§10.1): `GET /me/bridges`, `POST /me/bridges`. */
@Serializable
data class Bridge(
    val id: String,
    val net: String,
    val name: String = "",
    val about: String? = null,
    /** The owner's address (null only for a bridge a migration left without one). */
    val owner: String? = null,
    /** Its own user, `*net/owner`. */
    val user: String = "",
    val federated: Boolean = false,
    val reaches: List<ReachedHost> = emptyList(),
    val features: List<String> = emptyList(),
    @SerialName("relays_household") val relaysHousehold: Boolean = false,
    val disabled: Boolean = false,
    @SerialName("allow_refused") val allowRefused: Boolean = false,
    @SerialName("needs_approval") val needsApproval: Boolean = false,
    /** Why an admin must act on it. */
    val note: String? = null,
    val deleted: Boolean = false,
    @SerialName("created_at") val createdAt: String = "",
    /** `http` (the default) or `xmpp-component`. */
    val transport: String = "http",
    val component: BridgeComponent? = null,
    /** The lock a new portal starts with, when the server says (lookup's `bridge.level`). */
    val level: String? = null,
    /** Whether the bridge program is connected right now (§6.12: its user is online while it is). */
    val connected: Boolean = false,
    /** Set for a bridge the server runs itself (§10.10, Builtin.kt). */
    val builtin: BuiltinInfo? = null,
    /** An admin lets it carry calls (§10.11). */
    @SerialName("allow_calls") val allowCalls: Boolean = false,
    val lines: List<BridgeLine> = emptyList(),
)

/** `POST /me/bridges` → `{bridge, token}`; a component answers `{bridge, secret}`. */
@Serializable
data class NewBridge(val bridge: Bridge, val token: String? = null, val secret: String? = null) {
    /** What the owner copies: the token, or a component's secret. */
    val credential: String get() = token ?: secret.orEmpty()
}

/** A lookup option's bridge (`GET /lookup?addr=net/…`, §10.5). */
@Serializable
data class LookupBridge(
    val id: String = "",
    val name: String = "",
    val net: String = "",
    val user: String = "",
    val level: String? = null,
)

/** A network the apps know, as Add bridge offers it. */
data class NetPreset(
    val net: String,
    /** Name people see: "Matrix". */
    val name: String,
    /** What to type after the `/`: "name:server". */
    val example: String,
    val federated: Boolean,
    /** Hosts the bridge connects to, prefilled in Add bridge. */
    val reaches: List<String>,
    /** Matrix: ask for the homeserver, which becomes `reaches`. */
    val askHomeserver: Boolean = false,
    /** Phone: ask which company holds the number; its hosts become `reaches`. */
    val askProvider: Boolean = false,
)

/** A phone company the phone bridge has settings for (homewren-bridges/phone). */
data class PhoneProvider(val name: String, val hosts: List<String>)

/** What a person typed, when it names a network. */
data class BridgedQuery(val net: String, val text: String)

/** A bridge's state for its owner. */
enum class BridgeStatus(val label: String) {
    Active("Active"),
    Approval("Waiting for admin approval"),
    Disabled("Paused"),
    Deleted("Deleted"),
}

/** A hint under the New chat field: tapping it inserts [prefix]. */
data class BridgeHint(
    val net: String,
    /** "Matrix" */
    val label: String,
    /** "matrix/" */
    val prefix: String,
    /** "matrix/name:server" */
    val example: String,
    val status: BridgeStatus,
)

/** The one option `GET /lookup` gives for `net/…`, as the row shows it. */
data class BridgeRow(
    val net: String,
    /** "Matrix" */
    val label: String,
    /** "matrix/bob:matrix.org" */
    val addr: String,
    /** "Through your Matrix bridge." or why it can't be used. */
    val line: String,
    /** The lock a new chat starts with. */
    val level: ConvLevel,
    val available: Boolean,
    val code: String? = null,
    /** Show a way to Settings › Bridges. */
    val settings: Boolean = false,
)

/** A failed open, shown in place of the row. */
data class OpenError(val message: String, val retry: Boolean, val settings: Boolean)

/** Whether I may add a household member to a conversation, as far as bridges go. */
enum class PortalAdd { Ok, NotPortal, NotOwner, NoRelay }

object Bridges {
    // ---------------------------------------------------------------- networks

    /** Networks the apps know, in the order Add bridge offers them. */
    val PRESETS: List<NetPreset> = listOf(
        NetPreset("matrix", "Matrix", "name:server", federated = true, reaches = emptyList(), askHomeserver = true),
        NetPreset("discord", "Discord", "user or channel ID", federated = false, reaches = listOf("discord.com", "gateway.discord.gg", "cdn.discordapp.com", "media.discordapp.net")),
        NetPreset("whatsapp", "WhatsApp", "+number", federated = false, reaches = listOf("web.whatsapp.com", "*.whatsapp.net")),
        NetPreset("tel", "Phone", "+number", federated = false, reaches = emptyList(), askProvider = true),
    )

    val PHONE_PROVIDERS: List<PhoneProvider> = listOf(
        PhoneProvider("Telnyx", listOf("sip.telnyx.com", "sip.telnyx.ca", "api.telnyx.com")),
        PhoneProvider("Twilio", listOf("*.sip.twilio.com", "*.pstn.twilio.com", "api.twilio.com")),
        PhoneProvider("VoIP.ms", listOf("*.voip.ms")),
        PhoneProvider("Another SIP provider", emptyList()),
    )

    private val examples = mapOf(
        "signal" to "+number", "telegram" to "username", "sms" to "+number",
        "irc" to "nick", "slack" to "user or channel ID", "xmpp" to "name@server",
    )

    fun presetOf(net: String): NetPreset? = PRESETS.firstOrNull { it.net == net.lowercase() }

    /** What to type after `net/`: "name:server", "+number"; "ID" for a network the apps don't know. */
    fun exampleFor(net: String): String = net.lowercase().let { n -> presetOf(n)?.example ?: examples[n] ?: "ID" }

    /** A network code is lowercase `[a-z0-9-]{1,32}` (§10.1). */
    val NET_RE = Regex("^[a-z0-9-]{1,32}$")

    // ---------------------------------------------------------------- addresses

    private val bridgedRe = Regex("^\\*?[a-z0-9-]{1,32}/", RegexOption.IGNORE_CASE)
    private val bridgeUserRe = Regex("^\\*([a-z0-9-]{1,32})/(.+)$", RegexOption.IGNORE_CASE)

    /** `matrix/bob:matrix.org` or `*discord/alice`: an address only a bridge has (§3.2). */
    fun isBridgedAddr(addr: String?): Boolean = bridgedRe.containsMatchIn(addr.orEmpty())

    /**
     * Whether someone belongs in a people list (New chat, pickers, Admin › People): people and bots, never a bridge's
     * own user (`*net/owner`) or a bridged person (`net/id`), even if an older server still sends them.
     */
    fun inPeopleLists(addr: String?, kind: String?): Boolean =
        (kind == null || kind == "person" || kind == "bot") && !isBridgedAddr(addr)

    /** A bridge's own user `*net/owner` → its network and owner; null for anything else. */
    fun bridgeUserOf(addr: String?, domain: String? = null): Pair<String, String>? =
        bridgeUserRe.matchEntire(stripDomain(addr.orEmpty(), domain))?.let { it.groupValues[1].lowercase() to it.groupValues[2].lowercase() }

    /** A bridged address without the server's own domain (`matrix/bob:matrix.org@home.example` → `matrix/bob:matrix.org`). */
    fun stripDomain(addr: String, domain: String?): String {
        val d = domain.orEmpty().lowercase()
        return if (d.isNotEmpty() && addr.lowercase().endsWith("@$d")) addr.dropLast(d.length + 1) else addr
    }

    /**
     * An address as shown under a name: `@alice`, `@bob@example.com`, and a bridged person's `matrix/bob:matrix.org`
     * (no `@`; the own domain dropped).
     */
    fun addrLine(addr: String, domain: String? = null): String =
        if (isBridgedAddr(addr)) stripDomain(addr, domain) else "@" + addr.replace(Regex("^(xmpp|hfcp):", RegexOption.IGNORE_CASE), "")

    /**
     * The URL path segment for an address or ID: everything but `A-Z a-z 0-9 - _ . ! ~ ' ( )` percent-encoded, as
     * JavaScript's encodeURIComponent does, plus `*` (§3.2: an address is one path segment).
     */
    fun addrSegment(addr: String): String {
        val out = StringBuilder()
        for (b in addr.encodeToByteArray()) {
            val ch = (b.toInt() and 0xff).toChar()
            if (ch.isLetterOrDigit() && ch.code < 128 || ch in "-_.!~'()") out.append(ch)
            else out.append('%').append(HEX[(b.toInt() shr 4) and 0xf]).append(HEX[b.toInt() and 0xf])
        }
        return out.toString()
    }

    private const val HEX = "0123456789ABCDEF"

    /** `DELETE /conversations/{id}/members/{addr}`. */
    fun memberPath(conv: String, addr: String): String = "/conversations/${addrSegment(conv)}/members/${addrSegment(addr)}"

    /**
     * How a bridge's own user is named: "Your Discord bridge", "Alice’s Discord bridge". [ownerName] is the owner's
     * display name when known; [label] the network's name. Null for any other address.
     */
    fun bridgeUserName(addr: String, me: String?, label: String, ownerName: String? = null, domain: String? = null): String? {
        val (_, owner) = bridgeUserOf(addr, domain) ?: return null
        val mine = me != null && stripDomain(me, domain).lowercase() == owner
        if (mine) return "Your $label bridge"
        val who = ownerName?.takeIf { it.isNotBlank() } ?: owner.replaceFirstChar { it.uppercase() }
        return "$who’s $label bridge"
    }

    // ---------------------------------------------------------------- `net/…` in New chat (§10.5)

    /**
     * What a person typed, when it names a network: `Matrix/@bob:matrix.org` → (matrix, @bob:matrix.org);
     * `matrix/` → (matrix, ""). A bridge's own user (`*net/…`), a plain address and a name are null.
     */
    fun parseBridged(q: String): BridgedQuery? {
        val s = q.trim()
        val i = s.indexOf('/')
        if (i < 1) return null
        val net = s.substring(0, i).lowercase()
        if (!NET_RE.matches(net)) return null
        return BridgedQuery(net, s.substring(i + 1).trim())
    }

    /** The `target` to send (`net/text`), or null while there's nothing to look up (empty, or over 200 characters). */
    fun bridgedTarget(q: String): String? {
        val p = parseBridged(q) ?: return null
        if (p.text.isEmpty() || p.text.codePointCount() > 200) return null
        return "${p.net}/${p.text}"
    }

    private fun String.codePointCount(): Int {
        var n = 0
        var i = 0
        while (i < length) {
            i += if (this[i].isHighSurrogate() && i + 1 < length && this[i + 1].isLowSurrogate()) 2 else 1
            n++
        }
        return n
    }

    /**
     * Whether the bridge program is running: its user's live presence when we have it (your own bridges), else the
     * `connected` the server gave with the list. A paused or unapproved bridge never runs.
     */
    fun running(b: Bridge, live: com.amolven.homewren.core.state.PresenceState?): Boolean = when {
        b.deleted || b.disabled || b.needsApproval -> false
        b.builtin != null -> b.builtin.state == "running"
        live != null -> live != com.amolven.homewren.core.state.PresenceState.Offline
        else -> b.connected
    }

    fun status(b: Bridge): BridgeStatus = when {
        b.deleted -> BridgeStatus.Deleted
        b.needsApproval -> BridgeStatus.Approval
        b.disabled -> BridgeStatus.Disabled
        else -> BridgeStatus.Active
    }

    /**
     * Hints under the New chat field: with the field empty, one per bridge the person has; typing a network's name
     * (or `net/` with nothing after it) narrows them to that network. Nothing once they type an address or a name
     * that isn't a network.
     */
    fun hintsFor(q: String, bridges: List<Bridge>, label: (String) -> String = { Networks.label(it) }): List<BridgeHint> {
        val s = q.trim().lowercase()
        val live = bridges.filter { !it.deleted }
        fun hint(b: Bridge) = BridgeHint(b.net, label(b.net), "${b.net}/", "${b.net}/${exampleFor(b.net)}", status(b))
        if (s.isEmpty()) return live.map(::hint)
        parseBridged(s)?.let { p -> return if (p.text.isNotEmpty()) emptyList() else live.filter { it.net == p.net }.map(::hint) }
        if (s.length < 2 || s.any { it.isWhitespace() || it == '@' || it == ':' }) return emptyList()
        return live.filter { b -> b.net.startsWith(s) || label(b.net).lowercase().startsWith(s) || b.name.lowercase().startsWith(s) }.map(::hint)
    }

    /** The line shown when the person has no bridge at all. */
    const val NO_BRIDGES = "Connect a network in Settings › Bridges"

    // ---------------------------------------------------------------- the lookup row

    /** The one option `GET /lookup` gives for `net/…`, as the row shows it. */
    fun bridgeRow(o: LookupOption, label: (String) -> String = { Networks.label(it) }): BridgeRow {
        val net = (o.bridge?.net?.takeIf { it.isNotBlank() } ?: o.network).lowercase()
        val l = label(net)
        val code = if (o.available) null else o.code ?: "bridge.none"
        // Our own words for what the server decides (the same on every app); its `why` for anything else.
        val line = when {
            o.available -> "Through your $l bridge."
            code in OWN_CODES -> unavailableText(code, l)
            else -> sentence(o.why).ifEmpty { unavailableText(code, l) }
        }
        return BridgeRow(
            net = net, label = l, addr = o.addr, line = line,
            level = ConvLevel.of(o.level) ?: ConvLevel.of(o.bridge?.level) ?: ConvLevel.Platform,
            available = o.available, code = code,
            settings = code == "bridge.none" || code == "bridge.pending" || code == "bridge.offline",
        )
    }

    /** Codes the server decides itself, which the apps word themselves. */
    private val OWN_CODES = setOf("bridge.none", "bridge.pending", "bridge.offline")

    /** A server or bridge message as a sentence: capital first letter, a full stop. */
    fun sentence(text: String?): String {
        val t = text.orEmpty().trim()
        if (t.isEmpty()) return ""
        val c = t.replaceFirstChar { it.uppercase() }
        return if (c.last() in ".!?…") c else "$c."
    }

    private fun unavailableText(code: String?, l: String): String = when (code) {
        "bridge.none" -> "You haven’t connected $l. Add a $l bridge in Settings › Bridges."
        "bridge.pending" -> "Your $l bridge is waiting for an admin to approve it."
        "bridge.offline" -> "Your $l bridge is paused."
        "reach.denied" -> "Your account can’t reach other networks. Ask an admin."
        else -> "You can’t reach $l from here."
    }

    /** The progress line while the server asks the bridge (up to 20 s). */
    fun askingText(label: String): String = "Asking your $label bridge…"

    /** How long to wait for `POST /conversations {target}` (the server waits up to 20 s). */
    const val OPEN_TIMEOUT_MS: Long = 30_000

    /**
     * A failed open, shown in place of the row: the server's message, else ours; Retry where waiting could help;
     * Settings where the fix is there. [code] `timeout` and `network` are this app's own (no answer).
     */
    fun openError(status: Int?, code: String?, message: String?, label: String): OpenError {
        val c = code.orEmpty()
        val fallback = when (c) {
            "bad_request" -> "That isn’t something your $label bridge can open. Check the address."
            "bridge.none" -> "You haven’t connected $label. Add a $label bridge in Settings › Bridges."
            "bridge.pending" -> "Your $label bridge is waiting for an admin to approve it."
            "bridge.offline" -> "Your $label bridge didn’t answer. Is it running?"
            "bridge.not_found" -> "Your $label bridge found no such person or chat on $label."
            "bridge.not_allowed" -> "$label doesn’t allow your bridge to open that chat."
            "bridge.unreachable" -> "Your $label bridge can’t reach $label right now."
            "reach.denied" -> "Your account can’t reach other networks. Ask an admin."
            "timeout" -> "Your $label bridge didn’t answer in time."
            "network" -> "Can’t reach the server."
            else -> "Couldn’t open the chat on $label."
        }
        // What the server decides is said our way; what the bridge reports (not found, not allowed…) in its words.
        val own = message?.takeIf {
            it.isNotBlank() && !it.startsWith("The server answered with an error") && !it.startsWith("http_") && !it.startsWith("Server error") &&
                c !in OWN_CODES && c != "timeout"
        }?.let(::sentence)
        val retry = c in setOf("bridge.offline", "bridge.unreachable", "timeout", "network", "rate_limited") || (status ?: 0) >= 500
        return OpenError(own ?: fallback, retry, settings = c == "bridge.none" || c == "bridge.pending")
    }

    /** [openError] for what opening threw: the server's answer, no answer in time, or no connection. */
    fun openError(e: Throwable, label: String): OpenError = when {
        e is HfcpException -> openError(e.status, e.code, e.message, label)
        e.isNetwork && generateSequence(e.cause) { it.cause }.any { it::class.simpleName.orEmpty().contains("Timeout") } -> openError(null, "timeout", null, label)
        e.isNetwork -> openError(null, "network", null, label)
        else -> openError(null, null, e.message, label)
    }

    // ---------------------------------------------------------------- Settings › Bridges

    /**
     * The lock a new portal on this bridge starts with (§10.7): `platform` at best; a refused host's level, where
     * `platforms-e2ee` (amber) is red on a federated network until a chat reports it is end-to-end encrypted (fail
     * closed); a warned host's level. The phone network is always red (§10.7).
     */
    fun level(federated: Boolean, reaches: List<ReachedHost>, serverLevel: String? = null, net: String? = null): ConvLevel {
        if (net == Phone.TEL) return ConvLevel.Compromised
        if (serverLevel != null) ConvLevel.entries.firstOrNull { it.wire == serverLevel }?.let { return it }
        var l = ConvLevel.Platform
        for (r in reaches) {
            l = when {
                r.category == "platforms-e2ee" -> ConvLevel.worst(l, if (federated) ConvLevel.Compromised else ConvLevel.Middleman)
                r.level == "compromised" -> ConvLevel.worst(l, ConvLevel.Compromised)
                r.level == "middleman" -> ConvLevel.worst(l, ConvLevel.Middleman)
                r.action == "refuse" -> ConvLevel.Compromised
                else -> l
            }
        }
        return l
    }

    fun level(b: Bridge): ConvLevel = level(b.federated, b.reaches, b.level, b.net)

    /** The hosts in `reaches` that are refused (§5.4), which an admin must approve. */
    fun refusedHosts(reaches: List<ReachedHost>): List<ReachedHost> = reaches.filter { it.action == "refuse" }

    /** "discord.com, gateway.discord.gg" → [discord.com, gateway.discord.gg]. */
    fun hostsOf(text: String): List<String> =
        text.split(Regex("[\\s,]+")).map { it.trim().lowercase() }.filter { it.isNotEmpty() }.distinct()

    /** A Matrix homeserver as typed (`https://matrix.example.org:8448/`) → its host. */
    fun homeserverHost(text: String): String {
        var s = text.trim().lowercase()
        if (s.isEmpty()) return ""
        s = s.replace(Regex("^[a-z]+://"), "").replace(Regex("/.*$"), "")
        if (s.startsWith("[")) return s.replace(Regex("]:\\d+$"), "]")
        return s.replace(Regex(":\\d+$"), "")
    }

    /** The command that runs the bridge with its token (the bridge READMEs in homewren-bridges). [api] is the API base. */
    fun runCommand(net: String, api: String, token: String): String = when (net) {
        "discord" -> "HOMEWREN_BRIDGE_TOKEN=$token DISCORD_BOT_TOKEN=… ./homewren-discord -config discord-bridge.json"
        "matrix" -> "HCPM_HCP_API=$api HCPM_HCP_TOKEN=$token HCPM_SECRET_KEY=… ./hcp-matrix run"
        "tel" -> "HOMEWREN_BRIDGE_TOKEN=$token ./homewren-phone -config phone.json"
        else -> "HOMEWREN_URL=$api HOMEWREN_BRIDGE_TOKEN=$token ./your-bridge"
    }

    /** What else the run command needs: these bridges read the API address from their config file. */
    fun configNote(net: String, api: String): String = when (net) {
        "discord" -> "In discord-bridge.json, set \"hfcp_url\": \"$api\"."
        "tel" -> "In phone.json, set \"hfcp_url\": \"$api\". The README has the rest, provider by provider."
        else -> ""
    }

    /** Where the bridge's setup is described. */
    fun readmeFor(net: String): String = when (net) {
        "tel" -> "homewren-bridges/phone/README.md"
        "discord", "matrix" -> "homewren-bridges/$net/README.md"
        else -> "homewren-bridges/loopback/README.md"
    }

    // ---------------------------------------------------------------- household members in a portal (§10.6)

    /**
     * Whether I may add a household member to [c], as far as bridges go: a conversation with no bridge is
     * [PortalAdd.NotPortal] (the usual rules apply); in a portal only its owner adds, and only when every bridge
     * there is mine and relays household members.
     */
    fun portalAdd(c: Conversation, me: String?, mine: List<Bridge>, same: (String, String) -> Boolean): PortalAdd {
        if (c.bridges.isEmpty()) return PortalAdd.NotPortal
        val owner = c.members.firstOrNull { it.role == "owner" }
        if (c.type != "group" || me == null || owner == null || !same(owner.addr, me)) return PortalAdd.NotOwner
        val relays = c.bridges.all { b -> mine.any { x -> (if (b.id != null) x.id == b.id else x.net == b.net) && x.relaysHousehold } }
        return if (relays) PortalAdd.Ok else PortalAdd.NoRelay
    }

    /** The warning before adding a household member to a portal (apps MUST warn, §10.6). */
    fun relayWarning(label: String): String = "Their messages will go to $label through your bridge, labelled with their name."
}
