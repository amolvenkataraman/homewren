package com.amolven.homewren.core.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

// Calls through a bridge (spec §10.11): lines, the far side, transfers, and phone numbers in words.
// Web: lib/phone.ts (same behaviour, same words; the tests match too).

/** The line a call goes over: `<bridge id>/<line id>` and its label. */
@Serializable
data class CallLine(val id: String = "", val label: String = "")

/** The far side of a bridged call. [state]: calling, voicemail, dialing, ringing, answered, busy, no_answer, refused, failed. */
@Serializable
data class CallRemote(val addr: String = "", val state: String = "", val reason: String? = null)

/** This call is being passed on. [state]: ringing, talking, sent, returned, no_answer, declined, failed, taken_back, done. */
@Serializable
data class CallTransfer(val to: String = "", val call: String = "", val mode: String = "now", val state: String = "")

/** This call was passed to us. [state]: asking (its caller is on hold) or done. */
@Serializable
data class CallTransferredFrom(val by: String = "", val call: String = "", val mode: String = "now", val state: String = "", val returned: Boolean = false)

/** On a voicemail's message: the missed call it belongs to and how long it is. */
@Serializable
data class Voicemail(val call: String = "", val seconds: Int = 0)

/** `msg.status` (§10.4): a bridge delivered our message, or couldn't. */
@Serializable
data class MessageStatus(val message: String, val status: String = "", val reason: String? = null)

/** Someone allowed to call from a line. */
@Serializable
data class LinePerson(val addr: String, @SerialName("minutes_per_day") val minutesPerDay: Int? = null, val since: String = "")

/** A line of one of my bridges, with the people allowed on it (on a Bridge object). */
@Serializable
data class BridgeLine(val id: String, val label: String = "", val people: List<LinePerson> = emptyList())

/** `GET /me/lines`: a line I may call from. */
@Serializable
data class Line(
    /** `<bridge id>/<line id>` */
    val id: String,
    val net: String = "",
    val label: String = "",
    val owner: String = "",
    val own: Boolean = false,
    val available: Boolean = false,
    val why: String? = null,
    @SerialName("minutes_per_day") val minutesPerDay: Int? = null,
    @SerialName("minutes_left") val minutesLeft: Int? = null,
    val people: List<LinePerson> = emptyList(),
)

/** A day's use of a line by one person, without the numbers (the bridge and the phone company have those). */
@Serializable
data class LineUse(
    val day: String = "",
    val line: String = "",
    val addr: String = "",
    val calls: Int = 0,
    val seconds: Int = 0,
    val cost: Double = 0.0,
    val currency: String = "",
)

object Phone {
    /** The network code of phone numbers. */
    const val TEL = "tel"

    const val EMERGENCY_TEXT = "Chat can’t reach 911 or other emergency services. Use a phone."

    private val emergency = setOf("911", "112", "999", "000", "933", "988", "110", "118", "119", "08")
    private val written = Regex("^\\+?[\\d\\s().\\-–/]+$")

    /** Only digits, keeping a leading +. Letters and other marks make it null. */
    private fun digits(q: String): String? {
        val s = q.trim()
        if (!written.matches(s)) return null
        return (if (s.startsWith('+')) "+" else "") + s.filter { it in '0'..'9' }
    }

    /** 911, 112, 999… however they are written (1-911, +1 911). */
    fun isEmergency(q: String): Boolean {
        val n = digits(q)?.removePrefix("+") ?: return false
        return n in emergency || n in setOf("1911", "1933", "1988")
    }

    /**
     * A phone number as typed → E.164, or null while it isn't one. Ten digits are Canada and the US; other countries
     * need the + (or 011).
     */
    fun parse(q: String): String? {
        var d = digits(q)?.ifEmpty { null } ?: return null
        if (isEmergency(q)) return null
        if (d.startsWith("011")) d = "+" + d.drop(3)
        if (!d.startsWith("+")) {
            d = when {
                d.length == 10 -> "+1$d"
                d.length == 11 && d[0] == '1' -> "+$d"
                else -> return null
            }
        }
        val ok = if (d.startsWith("+1")) Regex("^\\+1[2-9]\\d{2}[2-9]\\d{6}$") else Regex("^\\+[2-9]\\d{6,14}$")
        return d.takeIf(ok::matches)
    }

    /** +14155550123 → "+1 415 555 0123"; other countries keep their digits. */
    fun pretty(n: String): String =
        Regex("^\\+1(\\d{3})(\\d{3})(\\d{4})$").matchEntire(n)?.groupValues?.let { "+1 ${it[1]} ${it[2]} ${it[3]}" } ?: n

    /** `tel/+14155550123` → its number, or null. */
    fun numberOf(addr: String?): String? = Regex("^tel/(\\+\\d+)").find(addr.orEmpty())?.groupValues?.get(1)

    // ---------------------------------------------------------------- the far side

    /** What to say under the name until the far side has answered. */
    fun remoteText(c: Call): String = when (c.remote?.state) {
        "dialing" -> "Dialling…"
        "ringing" -> "Ringing…"
        "voicemail" -> "Leaving a voicemail…"
        "busy" -> "Busy"
        "no_answer" -> "No answer"
        "refused" -> "Declined"
        "failed" -> "The call failed"
        else -> "Connecting…"
    }

    /** Why a call someone here placed ended without an answer, or null. */
    fun failure(c: Call): String? {
        if (c.remote?.state !in setOf("busy", "no_answer", "refused", "failed")) return null
        return c.remote?.reason?.ifBlank { null } ?: (remoteText(c) + ".")
    }

    // ---------------------------------------------------------------- transfers

    /** The line above an incoming call that was passed on. [name] names an address. */
    fun transferredText(c: Call, name: (String) -> String): String {
        val t = c.transferredFrom ?: return ""
        return when {
            t.returned -> "Back to you: nobody took the call"
            t.mode == "ask" -> "${name(t.by)} wants to pass this call to you"
            else -> "Transferred by ${name(t.by)}"
        }
    }

    /** What the person passing the call on sees, or "" when there's nothing under way. */
    fun transferText(c: Call, name: (String) -> String): String {
        val t = c.transfer ?: return ""
        val who = name(t.to)
        return when (t.state) {
            "ringing" -> "Ringing $who. The caller is on hold."
            "talking" -> "You’re talking to $who. The caller is on hold."
            "no_answer" -> "$who didn’t answer."
            "declined" -> "$who declined."
            "failed" -> "Couldn’t reach $who."
            else -> ""
        }
    }

    /** A transfer under way: the caller is on hold. */
    fun transferring(c: Call?): Boolean = c?.transfer?.state == "ringing" || c?.transfer?.state == "talking"

    /**
     * Who I can pass this call to: the people allowed on my line, or, for someone it was passed to, whoever gave it
     * to them.
     */
    fun transferTargets(c: Call?, lines: List<Line>): List<String> {
        val line = c?.line ?: return emptyList()
        if (c.state != "active" || transferring(c)) return emptyList()
        val from = c.transferredFrom
        if (from != null && !from.returned) return if (from.state == "asking") emptyList() else listOf(from.by)
        val l = lines.firstOrNull { it.id == line.id }
        return if (l?.own == true) l.people.map { it.addr } else emptyList()
    }

    // ---------------------------------------------------------------- lines and usage

    /** What to say about a line in a menu: whose it is, or why it can't be used. */
    fun lineNote(l: Line, name: (String) -> String): String = when {
        !l.available -> l.why?.ifBlank { null } ?: "Not available right now"
        l.own -> "Your number"
        else -> "${name(l.owner)}’s number, calls only" + (l.minutesLeft?.let { " · $it min left today" } ?: "")
    }

    /** What someone allowed on a line must be told (§10.11). */
    fun usageNotice(l: Line, name: (String) -> String): String =
        "${name(l.owner)} and the admins see how many calls you make on ${l.label}, how long they last and about what they cost. " +
            "The app doesn't list the numbers you call, but whoever runs the phone bridge can find them, and they are on the phone company's bill."

    fun minutes(seconds: Int): String = "${(seconds + 59) / 60} min"

    /** Daily totals added up per person and line, the most used first. */
    fun sumUsage(list: List<LineUse>): List<LineUse> =
        list.groupBy { Triple(it.addr, it.line, it.currency) }
            .map { (k, v) -> LineUse("", k.second, k.first, v.sumOf { it.calls }, v.sumOf { it.seconds }, v.sumOf { it.cost }, k.third) }
            .sortedByDescending { it.seconds }

    /** "about $0.42 USD", or "" when nothing was reported. */
    fun costText(cost: Double, currency: String): String {
        if (cost <= 0 || currency.isEmpty()) return ""
        val cents = maxOf(1L, kotlin.math.round(cost * 100).toLong())
        return "about $${cents / 100}.${(cents % 100).toString().padStart(2, '0')} $currency"
    }

    /** "0:07" on a voicemail. */
    fun length(seconds: Int): String = "${seconds / 60}:${(seconds % 60).toString().padStart(2, '0')}"
}
