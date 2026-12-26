package com.amolven.homewren.core.state

import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.text.DateNames
import com.amolven.homewren.core.text.Times
import kotlinx.datetime.DateTimeUnit
import kotlinx.datetime.Instant
import kotlinx.datetime.LocalTime
import kotlinx.datetime.TimeZone
import kotlinx.datetime.atTime
import kotlinx.datetime.plus
import kotlinx.datetime.toInstant
import kotlinx.datetime.toLocalDateTime
import kotlinx.serialization.Serializable
import kotlin.time.Duration.Companion.hours
import kotlin.time.Duration.Companion.minutes

/**
 * One person's presence (§6.12): `state` is online, idle, dnd or offline; `mobile` (only with online) when only
 * phones are in use. For yourself it also carries your stored `status` (auto, idle, dnd, invisible) and its `until`.
 */
@Serializable
data class PresenceInfo(
    val addr: String = "",
    val state: String = "offline",
    val mobile: Boolean = false,
    val status: String? = null,
    val until: String? = null,
)

/** `presence.snapshot` and `GET /presence`: everyone on this server who isn't offline, and you. */
@Serializable
data class PresenceSnapshot(val people: List<PresenceInfo> = emptyList(), val me: PresenceInfo? = null)

/** A push's payload (§6.7): ids only; `quiet` in do not disturb (wake and sync, no sound, no ringing). */
@Serializable
data class PushPayload(
    val v: Int = 1,
    val type: String = "",
    val conv: String? = null,
    val id: String? = null,
    val n: Long? = null,
    val call: String? = null,
    val kind: String? = null,
    val quiet: Boolean = false,
) {
    companion object {
        fun parse(json: String): PushPayload? = runCatching { Hfcp.json.decodeFromString(serializer(), json) }.getOrNull()
    }
}

/**
 * What an avatar's indicator shows. People without presence (bots, XMPP contacts elsewhere) get none, and so do
 * bridged people and people on other HFCP servers nobody has reported.
 */
enum class PresenceState(val label: String) {
    Online("online"),
    Mobile("online on phone"),
    Away("away"),
    Dnd("do not disturb"),
    Offline("offline"),
    ;

    companion object {
        /** Someone with presence: missing means offline. `mobile` counts only with online. */
        fun of(info: PresenceInfo?): PresenceState = when (info?.state) {
            "online" -> if (info.mobile) Mobile else Online
            "idle" -> Away
            "dnd" -> Dnd
            else -> Offline
        }
    }
}

/** The status you set yourself (`PUT /me/status`). */
enum class OwnStatus(val wire: String, val label: String) {
    Auto("auto", "Automatic"),
    Away("idle", "Away"),
    Dnd("dnd", "Do not disturb"),
    Invisible("invisible", "Invisible"),
    ;

    /** How others see you with this status. */
    val shows: PresenceState
        get() = when (this) {
            Auto -> PresenceState.Online
            Away -> PresenceState.Away
            Dnd -> PresenceState.Dnd
            Invisible -> PresenceState.Offline
        }

    companion object {
        fun of(wire: String?): OwnStatus = entries.firstOrNull { it.wire == wire } ?: Auto
    }
}

/** How long a status other than Automatic lasts. */
enum class StatusExpiry(val label: String) {
    HalfHour("30 minutes"),
    Hour("1 hour"),
    EightHours("8 hours"),
    Tomorrow("Until tomorrow (08:00)"),
    Never("Until I change it"),
}

object Presence {
    /** Ten minutes without touching the screen counts as away (with the app still open). */
    const val IDLE_MS = 10 * 60 * 1000L

    /**
     * Whether [addr] has presence at all: people on this server (`kind` person, no `network`, a bare address or one on
     * our [domain]), and your own bridges' users (`*discord/alice` is online while the bridge runs). Bots, other
     * people's bridge users and people on other servers have none: show nothing, not offline. Bridged people
     * (`net/id`) are [bridgedPerson]: they show only what their bridge reports.
     */
    fun has(addr: String?, kind: String? = "person", network: String? = null, me: String?, domain: String?): Boolean {
        val a = addr?.trim().orEmpty()
        if (a.isEmpty()) return false
        Bridges.bridgeUserOf(a, domain)?.let { (_, owner) ->
            val mine = me?.let { Addresses.localpart(it) }
            return mine != null && mine.equals(owner, ignoreCase = true)
        }
        if ((kind ?: "person") != "person" || network != null) return false
        if (Bridges.isBridgedAddr(a)) return false
        if (a.contains(':')) return false // xmpp:…, hfcp:…
        if ('@' in a) return domain != null && a.substringAfterLast('@').equals(domain.trim(), ignoreCase = true)
        return true
    }

    /**
     * Whether [addr] is a bridged person (`matrix/bob:example.org`, `kind: bridged`, §10.3). They have presence only
     * while their bridge reports it (§6.12): a known state shows with the usual shapes; unknown (never reported,
     * expired, the bridge stopped, or offline, which the server doesn't tell apart) shows nothing, not offline.
     */
    fun bridgedPerson(addr: String?, kind: String? = null, domain: String? = null): Boolean {
        val a = addr?.trim().orEmpty()
        if (a.isEmpty() || Bridges.bridgeUserOf(a, domain) != null) return false
        return kind == "bridged" || Bridges.isBridgedAddr(a)
    }

    /** Someone on another HFCP server (`bob@b.example`): they show a state only while their server tells ours one. */
    fun remoteHfcp(addr: String?, kind: String? = "person", network: String? = null, domain: String?): Boolean {
        val a = addr?.trim().orEmpty()
        if ((kind ?: "person") != "person" || (network ?: "hfcp") != "hfcp") return false
        if ('@' !in a || ':' in a || a.startsWith("*") || Bridges.isBridgedAddr(a)) return false
        return domain == null || !a.substringAfterLast('@').equals(domain.trim(), ignoreCase = true)
    }

    /** "Bob, away": the avatar's spoken name. */
    fun describe(name: String, state: PresenceState?): String = if (state == null) name else "$name, ${state.label}"

    /** Whether the phone counts as in use: in front, screen on, touched within ten minutes. */
    fun active(foreground: Boolean, screenOn: Boolean, lastInput: Long, now: Long): Boolean =
        foreground && screenOn && now - lastInput < IDLE_MS

    /** When a status chosen now with [expiry] ends; null for "until I change it". Tomorrow: the next 08:00 here. */
    fun expiryAt(expiry: StatusExpiry, now: Instant, zone: TimeZone): Instant? = when (expiry) {
        StatusExpiry.HalfHour -> now + 30.minutes
        StatusExpiry.Hour -> now + 1.hours
        StatusExpiry.EightHours -> now + 8.hours
        StatusExpiry.Never -> null
        StatusExpiry.Tomorrow -> {
            val today = now.toLocalDateTime(zone).date
            val eight = today.atTime(LocalTime(8, 0)).toInstant(zone)
            if (eight > now) eight else today.plus(1, DateTimeUnit.DAY).atTime(LocalTime(8, 0)).toInstant(zone)
        }
    }

    /** "until 14:30" today, "until tomorrow 08:00", "until Wed 08:00" later. */
    fun untilText(until: Instant, now: Instant, zone: TimeZone, names: DateNames = DateNames.English, use24: Boolean? = true): String {
        val clock = Times.time(until, zone, names, use24)
        val days = Times.daysAgo(now, until, zone)
        return when {
            days <= 0L -> "until $clock"
            days == 1L -> "until tomorrow $clock"
            else -> "until ${names.weekday(until.toLocalDateTime(zone).dayOfWeek, short = true)} $clock"
        }
    }

    /** Your stored status, if still in force (an expired one counts as automatic until the server says otherwise). */
    fun ownStatus(me: PresenceInfo?, now: Instant): OwnStatus {
        val s = OwnStatus.of(me?.status)
        val until = Times.parse(me?.until)
        return if (s != OwnStatus.Auto && until != null && until <= now) OwnStatus.Auto else s
    }

    /**
     * The line under your name: "Online" (automatic; "Away" when idle), else your status and how long it lasts:
     * "Do not disturb · until 14:30", "Invisible".
     */
    fun statusLine(me: PresenceInfo?, now: Instant, zone: TimeZone, names: DateNames = DateNames.English, use24: Boolean? = true): String {
        val status = ownStatus(me, now)
        if (status == OwnStatus.Auto) return PresenceState.of(me).label.replaceFirstChar { it.uppercase() }
        val until = Times.parse(me?.until)?.takeIf { it > now }
        return status.label + (until?.let { " · " + untilText(it, now, zone, names, use24) } ?: "")
    }

    /** Do not disturb: no sounds or pop-ups, calls don't ring. From your status, or your combined state. */
    fun quiet(me: PresenceInfo?, now: Instant): Boolean = me != null && (me.state == "dnd" || ownStatus(me, now) == OwnStatus.Dnd)
}

/**
 * Whether your status also shows on other servers and networks, and where (`GET`/`PUT /me/status-sharing`, §6.12).
 * The server never sends it over an amber or red lock, whatever [enabled] says.
 */
@Serializable
data class StatusSharing(val enabled: Boolean = true, val connections: List<ShareConnection> = emptyList())

/** One server or bridge you're connected to: its lock, whether your status goes there, and if not, [why]. */
@Serializable
data class ShareConnection(
    val kind: String = "",
    val name: String = "",
    val net: String? = null,
    val level: String = "",
    val shared: Boolean = false,
    val why: String? = null,
) {
    /** Its lock; a level this app doesn't know reads as the worst. */
    val lock: ConvLevel get() = ConvLevel.entries.firstOrNull { it.wire == level } ?: ConvLevel.Compromised

    /** Whether the status goes there, or why not. */
    val note: String
        get() = when {
            !shared -> listOfNotNull("Not shown.", why?.ifBlank { null }).joinToString(" ")
            kind == "bridge" -> "Shown on your account there."
            else -> "Shown to people there you have a chat with."
        }
}

/** Everyone's presence, keyed by canonical address. A snapshot replaces it all. */
class PresenceBook {
    private val people = HashMap<String, PresenceInfo>()

    /** Yours, with your status and its expiry. */
    var me: PresenceInfo? = null
        private set

    /** Whether the server has told us anything yet (until then, show nothing rather than everyone offline). */
    var known: Boolean = false
        private set

    fun snapshot(s: PresenceSnapshot, canon: (String) -> String) {
        people.clear()
        for (p in s.people) people[canon(p.addr)] = p
        s.me?.let { setMe(it, canon) }
        known = true
    }

    fun apply(p: PresenceInfo, canon: (String) -> String, mine: Boolean) {
        if (mine) {
            // A plain `presence` event about you may lack the status: keep the one we know.
            setMe(p.copy(status = p.status ?: me?.status, until = if (p.status != null) p.until else me?.until), canon)
            return
        }
        if (p.state == "offline") people.remove(canon(p.addr)) else people[canon(p.addr)] = p
    }

    fun setMe(p: PresenceInfo, canon: (String) -> String) {
        me = p
        people[canon(p.addr)] = p
    }

    operator fun get(canonAddr: String): PresenceInfo? = people[canonAddr]

    fun clear() {
        people.clear()
        me = null
        known = false
    }
}

/** For the wire: the WebSocket `presence` op. */
@Serializable
data class PresenceOp(
    val op: String = "presence",
    val active: Boolean? = null,
    val platform: String? = null,
    val status: String? = null,
    val until: String? = null,
)
