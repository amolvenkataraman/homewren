package com.amolven.homewren.core.calls

import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.core.text.Times
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlin.math.max
import kotlin.math.roundToLong

/**
 * The rules of calls (§6.9) that don't need a phone: when this device rings and stops, how a call log row reads for
 * whoever is looking at it, and who a media-server participant is. The web client's `call.ts` is the model.
 */
object Calls {
    /** Nobody answering within this long makes a call `missed` on the server; a device never rings longer. */
    const val RING_MS = 45_000L

    /** The Calls profile name in discovery's `profiles`. */
    const val PROFILE = "calls"

    // ---------------------------------------------------------------- ringing

    /**
     * Should this device ring for [c]? Not for our own calls (from any of our devices), not once we're in it on another
     * device or declined it anywhere, not when it isn't ringing any more, and not for one older than the ring timeout
     * (found in `/sync` or the cache after a restart).
     */
    fun shouldRing(c: Call, isMe: (String) -> Boolean, nowMs: Long): Boolean {
        if (!c.ringing || isMe(c.by) || c.voicemail) return false
        if (c.participants.any(isMe) || c.declined.any(isMe)) return false
        val started = Times.parse(c.startedAt)?.toEpochMilliseconds() ?: return true
        return nowMs - started <= RING_MS
    }

    /**
     * Should this device keep ringing for [c], once it started? Until the call ends, or one of our devices answers
     * (our address in `participants`) or declines (in `declined`). In a group, others answering or declining doesn't
     * stop it (§6.9, "Ringing stops"); the ring timeout does ([ringDeadline]).
     */
    fun keepsRinging(c: Call, isMe: (String) -> Boolean): Boolean =
        !c.ended && !c.voicemail && !isMe(c.by) && c.participants.none(isMe) && c.declined.none(isMe)

    /**
     * The call this device should be ringing for now, if any: the oldest that [shouldRing] allows and that wasn't
     * already dismissed here ([dismissed]: declined, answered or timed out on this device).
     */
    fun ringTarget(calls: Collection<Call>, isMe: (String) -> Boolean, nowMs: Long, dismissed: Set<String>): Call? =
        calls.filter { it.id !in dismissed && shouldRing(it, isMe, nowMs) }.minByOrNull { it.startedAt.orEmpty() }

    /** When ringing for [c] must stop at the latest (the ring timeout), in epoch milliseconds. */
    fun ringDeadline(c: Call, firstSeenMs: Long): Long {
        val started = Times.parse(c.startedAt)?.toEpochMilliseconds() ?: firstSeenMs
        return minOf(started, firstSeenMs) + RING_MS
    }

    /** May this person end [c] for everyone? The caller, or an owner of a group (§6.9). */
    fun canEndForEveryone(c: Call, isMe: (String) -> Boolean, group: Boolean, owner: Boolean): Boolean =
        isMe(c.by) || (group && owner)

    // ---------------------------------------------------------------- call log rows

    /** A call log row's words, and whether to show it as missed (red). */
    data class Line(val text: String, val missed: Boolean)

    fun line(m: Message, isMe: (String) -> Boolean): Line = line(m, isMe) { it }

    /**
     * A call log row worded for the person reading it (§6.9: the server's fallback is generic). The caller sees
     * "Voice call · No answer", "· Cancelled" or "· Declined"; someone who declined sees "You declined a voice call";
     * others see "Missed voice call"; an answered call shows its length, "Video call · 5 s".
     */
    fun line(m: Message, isMe: (String) -> Boolean, nameOf: (String) -> String): Line {
        val c = m.call ?: return Line(m.fallback ?: "Call", missed = m.fallback?.startsWith("Missed") == true)
        val kindCap = if (c.video) "Video call" else "Voice call"
        val kind = if (c.video) "video call" else "voice call"
        val caller = isMe(c.by)
        val iDeclined = c.declined.any(isMe)
        val started = Times.parse(c.startedAt)?.toEpochMilliseconds()
        val ended = Times.parse(c.endedAt)?.toEpochMilliseconds()
        val rec = if (c.recorded) " · Recorded" else ""
        if (caller) Phone.failure(c)?.let { return Line("$kindCap · ${it.removeSuffix(".")}", false) }
        // Passed on: whoever took it has the rest in their own log.
        c.transfer?.takeIf { it.state == "sent" || it.state == "done" }?.let { t ->
            val from = Times.parse(c.answeredAt)?.toEpochMilliseconds() ?: started
            val length = if (from != null && ended != null) " · ${duration(ended - from)}" else ""
            return Line("$kindCap$length · Passed to ${nameOf(t.to)}$rec", false)
        }
        return when (c.endReason) {
            "failed" -> Line("$kindCap failed", false)
            "declined" -> when {
                caller -> Line("$kindCap · Declined", false)
                iDeclined -> Line("You declined a $kind", false)
                else -> Line("Missed $kind", true)
            }
            "missed" -> when {
                caller -> {
                    // Hung up before the ring timeout: cancelled; otherwise nobody answered.
                    val cancelled = started != null && ended != null && ended - started < RING_MS - 2_000
                    Line("$kindCap · ${if (cancelled) "Cancelled" else "No answer"}", false)
                }
                iDeclined -> Line("You declined a $kind", false)
                else -> Line("Missed $kind", true)
            }
            else -> {
                val from = Times.parse(c.answeredAt)?.toEpochMilliseconds() ?: started
                if (from != null && ended != null) Line("$kindCap · ${duration(ended - from)}$rec", false) else Line(kindCap + rec, false)
            }
        }
    }

    /** "5 s", "3 min", "1 h 5 min" (the web client's wording). */
    fun duration(ms: Long): String {
        val s = max(0L, (ms / 1000.0).roundToLong())
        if (s < 60) return "$s s"
        val min = (s / 60.0).roundToLong()
        if (min < 60) return "$min min"
        return "${min / 60} h ${min % 60} min"
    }

    /** The running time on the call screen: "0:07", "12:34", "1:02:03". */
    fun clock(ms: Long): String {
        val s = max(0L, ms / 1000)
        val h = s / 3600
        val m = (s % 3600) / 60
        val sec = s % 60
        fun two(n: Long) = n.toString().padStart(2, '0')
        return if (h > 0) "$h:${two(m)}:${two(sec)}" else "$m:${two(sec)}"
    }

    // ---------------------------------------------------------------- media-server participants

    /**
     * Which member a media-server participant is (§6.9): the identity is a device id; the member's address is the
     * attribute `addr`, also in the metadata JSON. Never matched by display name.
     */
    fun participantAddr(attributes: Map<String, String>, metadata: String?): String? {
        attributes["addr"]?.takeIf { it.isNotBlank() }?.let { return it }
        if (metadata.isNullOrBlank()) return null
        return runCatching {
            val obj = Json.parseToJsonElement(metadata) as? JsonObject
            (obj?.get("addr") as? JsonPrimitive)?.takeIf { it.isString }?.content
        }.getOrNull()
    }

    /** One media-server participant (a device): its identity, the member's address if known, and whether it's us. */
    data class Who(val identity: String, val addr: String?, val local: Boolean)

    /**
     * Tile labels, by identity: "You" for this device; "You (other device)", "You (other device 2)" for our other
     * devices; the member's name, with "(2)" for a second device of the same person.
     */
    fun labels(people: List<Who>, isMe: (String) -> Boolean, nameOf: (String) -> String): Map<String, String> {
        val seen = HashMap<String, Int>()
        val out = LinkedHashMap<String, String>()
        for (p in people) {
            val mine = p.addr != null && isMe(p.addr)
            // Our own other devices are numbered among themselves, not with this one.
            val key = when {
                p.local -> ""
                mine -> "\u0000me"
                else -> p.addr ?: "?${p.identity}"
            }
            val n = (seen[key] ?: 0) + 1
            seen[key] = n
            out[p.identity] = when {
                p.local -> "You"
                mine -> if (n > 1) "You (other device $n)" else "You (other device)"
                else -> {
                    val name = p.addr?.let(nameOf)?.ifBlank { null } ?: "Someone"
                    if (n > 1) "$name ($n)" else name
                }
            }
        }
        return out
    }

    /** How many participants are other people (not our own other devices, not this device). */
    fun others(people: List<Who>, isMe: (String) -> Boolean): Int = people.count { !it.local && (it.addr == null || !isMe(it.addr)) }
}
