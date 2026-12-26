// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core.api

import com.amolven.homewren.core.text.DateNames
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.core.text.systemDateNames
import kotlinx.datetime.DatePeriod
import kotlinx.datetime.Instant
import kotlinx.datetime.LocalDate
import kotlinx.datetime.LocalDateTime
import kotlinx.datetime.LocalTime
import kotlinx.datetime.TimeZone
import kotlinx.datetime.atTime
import kotlinx.datetime.isoDayNumber
import kotlinx.datetime.plus
import kotlinx.datetime.toInstant
import kotlinx.datetime.toLocalDateTime
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/** A message my server sends at a time I chose (spec §7.1). Only I see it until then. */
@Serializable
data class Later(
    val id: String,
    val conv: String = "",
    val at: String = "",
    /** `waiting`, `sending` or `failed`. */
    val state: String = "waiting",
    /** Why it failed, or why it is tried again. */
    val error: String? = null,
    val type: String = Message.TYPE_TEXT,
    val body: Body? = null,
    @SerialName("reply_to") val replyTo: String? = null,
    val files: List<FileRef> = emptyList(),
) {
    val failed: Boolean get() = state == "failed"
    val sending: Boolean get() = state == "sending"

    /** Its words, or its file's name. */
    val text: String get() = body?.text?.ifBlank { null } ?: files.firstOrNull()?.name ?: "File"
}

@Serializable
data class LaterList(val later: List<Later> = emptyList())

/** The times "Send later" offers and how they read, in this device's time zone (web: lib/later.ts). */
object SendTimes {
    data class Quick(val label: String, val at: Instant)

    private const val HOUR = 3_600_000L
    private const val STEP = 300_000L

    /** The usual choices; ones too close to now are left out. */
    fun quick(now: Instant, zone: TimeZone): List<Quick> {
        val today = now.toLocalDateTime(zone).date
        fun at(days: Int, hour: Int) = today.plus(DatePeriod(days = days)).atTime(hour, 0).toInstant(zone)
        val ms = now.toEpochMilliseconds()
        val toMonday = 8 - today.dayOfWeek.isoDayNumber
        return buildList {
            add(Quick("In an hour", Instant.fromEpochMilliseconds((ms + HOUR + STEP - 1) / STEP * STEP)))
            at(0, 18).let { if (it.toEpochMilliseconds() - ms > 2 * HOUR) add(Quick("This evening", it)) }
            add(Quick("Tomorrow morning", at(1, 8)))
            if (toMonday != 1) add(Quick("Monday morning", at(toMonday, 8)))
        }
    }

    private val clock = Regex("""^(\d{1,2})(?:[:.h ]?(\d{2}))?\s*(?:([ap])\.?\s*(?:m\.?)?)?$""", RegexOption.IGNORE_CASE)

    /** A typed time: "18:30", "1830", "8", "6:30 pm", "8am"; null when it isn't one. */
    fun parseClock(text: String): LocalTime? {
        val m = clock.matchEntire(text.trim()) ?: return null
        val minute = m.groupValues[2].ifEmpty { "0" }.toInt()
        var hour = m.groupValues[1].toInt()
        when (m.groupValues[3].lowercase()) {
            "a" -> if (hour !in 1..12) return null else hour %= 12
            "p" -> if (hour !in 1..12) return null else hour = hour % 12 + 12
        }
        return if (hour in 0..23 && minute in 0..59) LocalTime(hour, minute) else null
    }

    /** What a time field shows for [t]: always something [parseClock] reads, so not the phone language's own AM and PM. */
    fun clockText(t: LocalTime, use24: Boolean): String {
        val minute = t.minute.toString().padStart(2, '0')
        if (use24) return "${t.hour.toString().padStart(2, '0')}:$minute"
        return "${(t.hour + 11) % 12 + 1}:$minute ${if (t.hour < 12) "AM" else "PM"}"
    }

    /** What is wrong with a chosen time, or null. */
    fun error(at: Instant?, now: Instant): String? = when {
        at == null -> "Choose a day and a time."
        at <= now -> "That time has passed."
        at.toEpochMilliseconds() - now.toEpochMilliseconds() > 365L * 24 * HOUR -> "That is more than a year away."
        else -> null
    }

    /** "today 18:00", "tomorrow 08:00", "Sat, 9 Jan, 08:00". */
    fun read(iso: String, now: Instant, zone: TimeZone, use24: Boolean? = null, names: DateNames = systemDateNames()): String {
        val at = Times.parse(iso) ?: return ""
        val time = Times.time(at, zone, names, use24)
        val local = at.toLocalDateTime(zone)
        return when (Times.daysAgo(at, now, zone)) {
            0L -> "today $time"
            -1L -> "tomorrow $time"
            else -> "${names.weekday(local.dayOfWeek, short = true)}, ${local.dayOfMonth} ${names.month(local.month)}, $time"
        }
    }

    /** The line above the message box: what waits in one chat, soonest first. */
    fun summary(list: List<Later>, now: Instant, zone: TimeZone, use24: Boolean? = null, names: DateNames = systemDateNames()): String = when {
        list.isEmpty() -> ""
        list.any { it.failed } -> "A message to send later wasn’t sent"
        list.size == 1 -> "Sends ${read(list[0].at, now, zone, use24, names)} · ${list[0].text}"
        else -> "${list.size} messages to send later, next ${read(list[0].at, now, zone, use24, names)}"
    }

    /** What one of them says about itself. */
    fun state(l: Later, now: Instant, zone: TimeZone, use24: Boolean? = null, names: DateNames = systemDateNames()): String = when {
        l.failed -> "Not sent: ${l.error.orEmpty()}"
        l.sending -> "Sending…"
        l.error != null -> "Waiting. ${l.error}"
        else -> "Sends ${read(l.at, now, zone, use24, names)}"
    }
}
