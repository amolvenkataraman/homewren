package com.amolven.homewren.core

import com.amolven.homewren.core.text.DateNames
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.datetime.DayOfWeek
import kotlinx.datetime.LocalDateTime
import kotlinx.datetime.Month
import kotlinx.datetime.toJavaLocalDateTime
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.time.format.TextStyle
import java.util.Locale

/** Blocking reads (an upload's bytes) run here. */
internal actual val ioDispatcher: CoroutineDispatcher = Dispatchers.IO

/** The phone language's date words, from java.time. */
internal class JavaDateNames(private val locale: Locale) : DateNames {
    override fun weekday(day: DayOfWeek, short: Boolean): String =
        java.time.DayOfWeek.of(day.ordinal + 1).getDisplayName(if (short) TextStyle.SHORT else TextStyle.FULL, locale)

    override fun month(month: Month): String = java.time.Month.of(month.ordinal + 1).getDisplayName(TextStyle.SHORT, locale)

    override fun amPm(hour: Int): String =
        DateTimeFormatter.ofPattern("a", locale).format(java.time.LocalTime.of(hour, 0))

    override fun shortTime(t: LocalDateTime): String =
        DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT).withLocale(locale).format(t.toJavaLocalDateTime())
}

internal actual class Lock actual constructor() {
    private val lock = java.util.concurrent.locks.ReentrantLock()

    actual fun <T> withLock(block: () -> T): T {
        lock.lock()
        try {
            return block()
        } finally {
            lock.unlock()
        }
    }
}

internal actual fun builtInThirdPartyJson(): String =
    Lock::class.java.getResourceAsStream("/hfcp/third-party-hosts.json")?.use { it.readBytes().decodeToString() }
        ?: error("The built-in third-party list is missing from the build (core copies it from spec/third-party-hosts.json).")
