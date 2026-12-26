package com.amolven.homewren

import android.content.Context
import android.os.Build
import java.io.File

/**
 * The app's own crash log: no crash-reporting service (spec §1 principle 10), just the last few crashes in
 * `filesDir/crash.txt`, which the person can send to someone they choose as an ordinary HFCP message (Account ›
 * Send crash log to…).
 *
 * A trace keeps only exception class names and stack frames, never an exception's message: messages can carry
 * message text, addresses, URLs with signed media links or tokens. The release build's frames are obfuscated; R8's
 * mapping for each versionCode is kept at build time (app/build/mappings/<versionCode>.txt) to read them.
 */
object CrashLog {
    /** Crashes kept, newest last. */
    const val KEEP = 3

    /** Frames kept per exception and cause; the rest is "… n more". */
    const val FRAMES = 40

    /** Under the server's 16,000-character message limit, with room for the header. */
    const val MAX_CHARS = 12_000

    private const val FILE = "crash.txt"
    private const val SEPARATOR = "\n----\n"

    fun file(context: Context): File = File(context.filesDir, FILE)

    /** Installs the handler; the previous one (the platform's "app stopped") still runs after it. */
    fun install(context: Context) {
        val app = context.applicationContext
        val previous = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { thread, e ->
            runCatching { record(app, thread.name, e) }
            previous?.uncaughtException(thread, e)
        }
    }

    /** The kept log, or null when there is none. */
    fun read(context: Context): String? = runCatching { file(context).takeIf { it.exists() }?.readText()?.ifBlank { null } }.getOrNull()

    /** How many crashes the log holds. */
    fun count(text: String?): Int = text?.split(SEPARATOR)?.count { it.isNotBlank() } ?: 0

    fun clear(context: Context) {
        file(context).delete()
    }

    /** The message that carries the log: what it is, which build, then the traces. */
    fun message(context: Context, text: String): String {
        val version = runCatching { context.packageManager.getPackageInfo(context.packageName, 0) }.getOrNull()
        val code = version?.longVersionCode ?: 0
        return ("Crash log from the Android app ${version?.versionName.orEmpty()} (versionCode $code). It holds stack traces " +
            "only, no message text.\n\n" + text).take(MAX_CHARS + 400)
    }

    private fun record(context: Context, thread: String, e: Throwable) {
        val version = runCatching { context.packageManager.getPackageInfo(context.packageName, 0) }.getOrNull()
        val entry = buildString {
            append("time ").append(java.time.Instant.now().toString())
            append(" · app ").append(version?.versionName.orEmpty()).append(" (").append(version?.longVersionCode ?: 0).append(")")
            append(" · Android ").append(Build.VERSION.SDK_INT)
            append(" · thread ").append(thread.take(40)).append('\n')
            append(trace(e))
        }
        val f = file(context)
        val old = runCatching { f.takeIf { it.exists() }?.readText() }.getOrNull().orEmpty()
        var all = (old.split(SEPARATOR).filter { it.isNotBlank() } + entry).takeLast(KEEP)
        while (all.size > 1 && all.sumOf { it.length + SEPARATOR.length } > MAX_CHARS) all = all.drop(1)
        val text = all.joinToString(SEPARATOR).take(MAX_CHARS)
        val tmp = File(f.parentFile, "$FILE.tmp")
        tmp.writeText(text)
        tmp.renameTo(f)
    }

    /** Class names and frames of [e] and its causes; never [Throwable.message]. */
    fun trace(e: Throwable): String = buildString {
        var t: Throwable? = e
        val seen = HashSet<Throwable>()
        var first = true
        while (t != null && seen.add(t)) {
            if (!first) append("Caused by: ")
            first = false
            append(t.javaClass.name).append('\n')
            val frames = t.stackTrace
            frames.take(FRAMES).forEach { append("\tat ").append(it.toString()).append('\n') }
            if (frames.size > FRAMES) append("\t… ").append(frames.size - FRAMES).append(" more\n")
            t = t.cause
        }
    }
}
