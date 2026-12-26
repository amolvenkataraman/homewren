package com.amolven.homewren.core.text

import kotlinx.datetime.DayOfWeek
import kotlinx.datetime.Instant
import kotlinx.datetime.LocalDateTime
import kotlinx.datetime.Month
import kotlinx.datetime.TimeZone
import kotlinx.datetime.daysUntil
import kotlinx.datetime.toLocalDateTime

/**
 * The phone's language's words for dates. The rules in [Times] are shared; the words come from the platform
 * ([systemDateNames]: java.time on Android; an iOS port uses NSDateFormatter).
 */
interface DateNames {
    /** "Monday", or "Mon" when [short]. */
    fun weekday(day: DayOfWeek, short: Boolean): String

    /** "Dec". */
    fun month(month: Month): String

    /** "AM" or "PM" for an hour of the day (0–23). */
    fun amPm(hour: Int): String

    /** The phone's own short time style ("14:02", "2:02 PM"), for when the app doesn't know the 24-hour setting. */
    fun shortTime(t: LocalDateTime): String

    /** English names, for tests and as a fallback. */
    object English : DateNames {
        override fun weekday(day: DayOfWeek, short: Boolean): String {
            val name = day.name.lowercase().replaceFirstChar { it.uppercase() }
            return if (short) name.take(3) else name
        }

        override fun month(month: Month): String = month.name.take(3).lowercase().replaceFirstChar { it.uppercase() }
        override fun amPm(hour: Int): String = if (hour < 12) "AM" else "PM"
        override fun shortTime(t: LocalDateTime): String = Times.hm(t, true, this)
    }
}

/** The phone's current language. */
expect fun systemDateNames(): DateNames

/** Now, as an instant (one place, so the platform clock is not read all over the code). */
fun now(): Instant = kotlinx.datetime.Clock.System.now()

/** Milliseconds since the epoch, now. */
fun nowMillis(): Long = now().toEpochMilliseconds()

/** Times as the chat shows them, in the phone's zone and language (web: fmtTime, fmtSeparator, fmtListTime). */
object Times {
    /** Server times are RFC 3339 (`2026-12-14T19:02:11.284Z`, or with an offset); null when it isn't one. */
    fun parse(iso: String?): Instant? {
        if (iso.isNullOrBlank()) return null
        return runCatching { Instant.parse(iso) }.getOrNull()
    }

    fun millis(iso: String?): Long = parse(iso)?.toEpochMilliseconds() ?: 0L

    private fun two(n: Int) = n.toString().padStart(2, '0')

    internal fun hm(t: LocalDateTime, use24: Boolean, names: DateNames): String =
        if (use24) "${two(t.hour)}:${two(t.minute)}"
        else "${(t.hour % 12).let { if (it == 0) 12 else it }}:${two(t.minute)} ${names.amPm(t.hour)}"

    /** "14:02" or "2:02 PM", as the phone's language writes it. [use24] overrides with the phone's 24-hour setting. */
    fun time(at: Instant, zone: TimeZone, names: DateNames = systemDateNames(), use24: Boolean? = null): String {
        val local = at.toLocalDateTime(zone)
        return if (use24 == null) names.shortTime(local) else hm(local, use24, names)
    }

    /** Whole days from [at]'s day to [now]'s day, in [zone]: 0 today, 1 yesterday. */
    fun daysAgo(at: Instant, now: Instant, zone: TimeZone): Long =
        at.toLocalDateTime(zone).date.daysUntil(now.toLocalDateTime(zone).date).toLong()

    /** The label between messages: "Today 14:02", "Yesterday 09:10", "Monday 18:30", "Mon, 7 Dec 18:30", "7 Dec 2025 18:30". */
    fun separator(at: Instant, now: Instant, zone: TimeZone, names: DateNames = systemDateNames(), use24: Boolean? = null): String =
        "${day(at, now, zone, names)} ${time(at, zone, names, use24)}"

    /** A chat's day divider: "Today", "Yesterday", the weekday within a week, else "Tue, 2 Dec" (or with the year). */
    fun day(at: Instant, now: Instant, zone: TimeZone, names: DateNames = systemDateNames()): String {
        val days = daysAgo(at, now, zone)
        val local = at.toLocalDateTime(zone)
        val day = when {
            days == 0L -> "Today"
            days == 1L -> "Yesterday"
            days in 2..6 -> names.weekday(local.dayOfWeek, short = false)
            local.year == now.toLocalDateTime(zone).year ->
                "${names.weekday(local.dayOfWeek, short = true)}, ${local.dayOfMonth} ${names.month(local.month)}"
            else -> "${local.dayOfMonth} ${names.month(local.month)} ${local.year}"
        }
        return day
    }

    /** Compact time for the conversation list: the time today, the weekday this week, else the date. */
    fun listTime(at: Instant, now: Instant, zone: TimeZone, names: DateNames = systemDateNames(), use24: Boolean? = null): String {
        val days = daysAgo(at, now, zone)
        val local = at.toLocalDateTime(zone)
        return when {
            days <= 0L -> time(at, zone, names, use24)
            days < 7 -> names.weekday(local.dayOfWeek, short = true)
            local.year == now.toLocalDateTime(zone).year -> "${local.dayOfMonth} ${names.month(local.month)}"
            else -> "${local.dayOfMonth}/${local.monthNumber}/${two(local.year % 100)}"
        }
    }

    /** Whether two instants fall on the same day in [zone]. */
    fun sameDay(a: Instant, b: Instant, zone: TimeZone): Boolean = a.toLocalDateTime(zone).date == b.toLocalDateTime(zone).date

    /** Whole minutes from [from] to [to], at least 1 for any call that connected; null if either is missing. */
    fun minutesBetween(from: String?, to: String?): Long? {
        val a = parse(from) ?: return null
        val b = parse(to) ?: return null
        return (b - a).inWholeMinutes.coerceAtLeast(0)
    }

    /** "under a minute", "12 min", "1 h 5 min". */
    fun duration(minutes: Long): String = when {
        minutes < 1 -> "under a minute"
        minutes < 60 -> "$minutes min"
        minutes % 60 == 0L -> "${minutes / 60} h"
        else -> "${minutes / 60} h ${minutes % 60} min"
    }
}
