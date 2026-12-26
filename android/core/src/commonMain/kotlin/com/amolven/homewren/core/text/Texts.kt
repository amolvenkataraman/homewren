package com.amolven.homewren.core.text

import com.amolven.homewren.core.calls.Calls

import com.amolven.homewren.core.api.Body
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.core.api.Span
import com.amolven.homewren.core.net.Urls
import kotlin.math.roundToLong
import kotlin.uuid.Uuid

/** Message text rules shared by the chat, the list, notifications and reply quotes (web: lib/text.tsx). */
object Texts {
    private val safeSchemes = setOf("http", "https", "mailto")

    /** The link if it is http, https or mailto; otherwise null. Nothing else is ever opened from a message. */
    fun safeHref(href: String?): String? {
        if (href.isNullOrBlank()) return null
        if (href.any { it.isWhitespace() || it == '<' || it == '>' || it == '"' }) return null
        val scheme = Urls.scheme(href) ?: return null
        return href.takeIf { scheme in safeSchemes }
    }

    private val linkPattern = Regex("""\b(?:https?://|mailto:)[^\s<>"]+""", RegexOption.IGNORE_CASE)
    private val trailing = Regex("""[.,;:!?'")\]]+$""")

    /** Finds http(s) and mailto links in typed text and returns link spans (offsets in code points, §6.5). */
    fun linkSpans(text: String): List<Span> = linkPattern.findAll(text).mapNotNull { match ->
        val url = match.value.replace(trailing, "")
        if (url.isEmpty() || safeHref(url) == null) return@mapNotNull null
        val s = codePoints(text, 0, match.range.first)
        Span(t = "link", s = s, e = s + codePoints(url, 0, url.length), href = url)
    }.toList()

    /** A body for what someone typed: the text plus spans for its links and for the [people] (name to address) it mentions. */
    fun makeBody(text: String, people: List<Pair<String, String>> = emptyList()): Body {
        val links = linkSpans(text)
        return Body(text, (links + com.amolven.homewren.core.api.Bots.mentions(text, people, links)).sortedBy { it.s })
    }

    /** Under a message that didn't go out: why, when the server or the app said, and that a tap tries again. */
    fun notSent(why: String?): String = listOfNotNull("Not sent", why?.trim()?.trimEnd('.')?.ifBlank { null }).joinToString(": ") + ". Tap to retry"

    /**
     * One line for the conversation list, notifications and reply quotes. Call log rows are worded for the viewer
     * ([isMe] says who that is; see [Calls.line]).
     */
    fun preview(m: Message?, isMe: (String) -> Boolean = { false }, nameOf: (String) -> String = { it }): String {
        if (m == null) return ""
        if (m.deleted) return "Message deleted"
        m.voicemail?.let { return "Voicemail · ${Phone.length(it.seconds)}" }
        return when (m.type) {
            Message.TYPE_TEXT -> m.body?.text.orEmpty()
            Message.TYPE_FILE -> m.body?.text?.takeIf { it.isNotBlank() } ?: run {
                val f = m.files.firstOrNull()
                when {
                    f == null || f.isImage -> if (m.files.size > 1) "${m.files.size} photos" else "Photo"
                    else -> f.name ?: "File"
                }
            }
            Message.TYPE_CALL -> Calls.line(m, isMe, nameOf).text
            else -> m.fallback ?: m.body?.text ?: "Unsupported message"
        }
    }

    /** "Asha Rao" → "AR", "dad" → "D". */
    fun initials(name: String): String {
        val parts = name.trim().split(Regex("\\s+")).filter { it.isNotEmpty() }
        val first = parts.firstOrNull()?.let(::firstGrapheme) ?: "?"
        val second = if (parts.size > 1) firstGrapheme(parts.last()) else ""
        return (first + second).uppercase()
    }

    /** The first code point of [s] (a whole emoji or letter, never half a surrogate pair). */
    fun firstGrapheme(s: String): String = when {
        s.isEmpty() -> ""
        s.length > 1 && s[0].isHighSurrogate() && s[1].isLowSurrogate() -> s.substring(0, 2)
        else -> s.substring(0, 1)
    }

    /** The UTF-16 index of code point number [cp] in [s]. */
    fun offsetByCodePoints(s: String, cp: Int): Int {
        var i = 0
        var n = 0
        while (n < cp && i < s.length) {
            i += if (s[i].isHighSurrogate() && i + 1 < s.length && s[i + 1].isLowSurrogate()) 2 else 1
            n++
        }
        return i
    }

    /** Code points in [s] from [from] to [to] (UTF-16 indexes): the unit HFCP's span offsets count in (§6.5). */
    fun codePoints(s: String, from: Int, to: Int): Int {
        var n = 0
        var i = from
        while (i < to) {
            i += if (s[i].isHighSurrogate() && i + 1 < to && s[i + 1].isLowSurrogate()) 2 else 1
            n++
        }
        return n
    }

    /** "183 KB", "1.4 MB". */
    fun bytes(n: Long?): String = when {
        n == null -> ""
        n < 1024 -> "$n B"
        n < 1024 * 1024 -> "${(n / 1024.0).roundToLong()} KB"
        else -> (n * 10 / (1024.0 * 1024.0)).roundToLong().let { "${it / 10}.${it % 10} MB" }
    }

    /** A fresh txn for a send (§7): a random UUID. */
    fun newTxn(): String = Uuid.random().toString()

    /** What a span does to the text it covers. */
    enum class Style { Bold, Italic, Code, Link, Mention }

    /** A run of text with the styles that cover it; [start] and [end] are UTF-16 indices into the body's text. */
    data class Segment(val start: Int, val end: Int, val styles: Set<Style>, val href: String? = null, val mention: String? = null)

    /**
     * Cuts a body's text at every span boundary (§6.5: offsets in code points, `e` exclusive) and returns the
     * pieces with the styles that cover them, in UTF-16 indices for the UI. Spans out of range are clamped; links
     * whose href isn't http, https or mailto are dropped.
     */
    fun segments(body: Body): List<Segment> {
        val text = body.text
        val points = codePoints(text, 0, text.length)
        fun index(cp: Int): Int = offsetByCodePoints(text, cp.coerceIn(0, points))
        val spans = body.spans.mapNotNull { span ->
            val style = when (span.t) {
                "bold" -> Style.Bold
                "italic" -> Style.Italic
                "code" -> Style.Code
                "link" -> if (safeHref(span.href) != null) Style.Link else return@mapNotNull null
                "mention" -> Style.Mention
                else -> return@mapNotNull null
            }
            val s = span.s.coerceIn(0, points)
            val e = span.e.coerceIn(0, points)
            if (e <= s) null else Triple(index(s), index(e), span to style)
        }
        if (spans.isEmpty()) return if (text.isEmpty()) emptyList() else listOf(Segment(0, text.length, emptySet()))
        val cuts = (spans.flatMap { listOf(it.first, it.second) } + 0 + text.length).distinct().sorted()
        return cuts.zipWithNext().mapNotNull { (a, b) ->
            if (a >= b) return@mapNotNull null
            val covering = spans.filter { it.first <= a && it.second >= b }
            val styles = covering.map { it.third.second }.toSet()
            Segment(
                a, b, styles,
                href = covering.firstOrNull { it.third.second == Style.Link }?.third?.first?.href,
                mention = covering.firstOrNull { it.third.second == Style.Mention }?.third?.first?.addr,
            )
        }
    }
}
