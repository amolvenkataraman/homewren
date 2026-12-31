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

    /** A body for what someone typed: Discord-style Markdown spans, links, and mentions for [people]. */
    fun makeBody(text: String, people: List<Pair<String, String>> = emptyList()): Body {
        val (plain, mdSpans) = parseMarkdown(text)
        val codeRanges = mdSpans.filter { it.t == "code" || it.t == "codeblock" }
        fun inCode(s: Int, e: Int) = codeRanges.any { s < it.e && e > it.s }
        val links = linkSpans(plain).filter { !inCode(it.s, it.e) }
        val mentions = com.amolven.homewren.core.api.Bots.mentions(plain, people, links + codeRanges)
        return Body(plain, (mdSpans + links + mentions).sortedBy { it.s })
    }

    private val mdUrlPattern = Regex("""^(?:https?://|mailto:)[^\s<>"]+""", RegexOption.IGNORE_CASE)
    private fun isWordChar(c: Char): Boolean = c in 'a'..'z' || c in 'A'..'Z' || c in '0'..'9' || c == '_'

    /**
     * Parses Discord-style Markdown into plain text + HFCP codepoint spans:
     * ```lang\n...\n```, `...`, ***...***, **...**, *...*, _..._ (word-boundary single underline), ~~...~~, ||...||.
     */
    fun parseMarkdown(input: String): Pair<String, List<Span>> {
        val buf = StringBuilder()
        val spans = ArrayList<Span>()
        var cp = 0

        fun appendPlain(s: String) {
            if (s.isEmpty()) return
            buf.append(s)
            cp += codePoints(s, 0, s.length)
        }

        fun findClose(src: String, from: Int, delim: String, allowNewline: Boolean): Int {
            var i = from
            while (i <= src.length - delim.length) {
                if (!allowNewline && src[i] == '\n') return -1
                if (src[i] == '\\' && i + 1 < src.length) {
                    i += 2
                    continue
                }
                if (src.startsWith(delim, i)) {
                    if (delim == "*" && i + 1 < src.length && src[i + 1] == '*') {
                        if (i + 2 < src.length && src[i + 2] == '*') return i
                        i += 2
                        continue
                    }
                    if (delim == "_" && i + 1 < src.length && src[i + 1] == '_') {
                        i += 2
                        continue
                    }
                    return i
                }
                i++
            }
            return -1
        }

        fun parse(src: String) {
            var i = 0
            while (i < src.length) {
                if (src[i] == '\\' && i + 1 < src.length && src[i + 1] in "*_~|`\\") {
                    appendPlain(src[i + 1].toString())
                    i += 2
                    continue
                }
                if (src.startsWith("```", i)) {
                    val close = src.indexOf("```", i + 3)
                    if (close != -1) {
                        var inner = src.substring(i + 3, close)
                        var lang: String? = null
                        val nl = inner.indexOf('\n')
                        if (nl != -1) {
                            val first = inner.substring(0, nl).trim()
                            if (first.isNotEmpty() && first.length <= 32 && first.all { it.isLetterOrDigit() || it in "_+#.-" }) {
                                lang = first
                                inner = inner.substring(nl + 1)
                            } else if (first.isEmpty()) {
                                inner = inner.substring(nl + 1)
                            }
                        }
                        if (inner.endsWith("\n")) inner = inner.dropLast(1)
                        if (inner.isNotEmpty()) {
                            val s = cp
                            appendPlain(inner)
                            spans += Span(t = "codeblock", s = s, e = cp, lang = lang)
                            i = close + 3
                            continue
                        }
                    }
                }
                if (src[i] == '`') {
                    val close = src.indexOf('`', i + 1)
                    if (close > i + 1 && !src.substring(i + 1, close).contains('\n')) {
                        val s = cp
                        appendPlain(src.substring(i + 1, close))
                        spans += Span(t = "code", s = s, e = cp)
                        i = close + 1
                        continue
                    }
                }
                if ((src[i] == 'h' || src[i] == 'H' || src[i] == 'm' || src[i] == 'M') &&
                    (i == 0 || src[i - 1].isWhitespace() || src[i - 1] in "([{\"'<")
                ) {
                    val m = mdUrlPattern.find(src.substring(i))
                    if (m != null) {
                        appendPlain(m.value)
                        i += m.value.length
                        continue
                    }
                }
                if (src.startsWith("***", i) && i + 3 < src.length && !src[i + 3].isWhitespace()) {
                    val close = findClose(src, i + 3, "***", true)
                    if (close > i + 3 && !src[close - 1].isWhitespace()) {
                        val s = cp
                        parse(src.substring(i + 3, close))
                        if (cp > s) {
                            spans += Span(t = "bold", s = s, e = cp)
                            spans += Span(t = "italic", s = s, e = cp)
                        }
                        i = close + 3
                        continue
                    }
                }
                if (src.startsWith("**", i) && i + 2 < src.length && src[i + 2] != '*' && !src[i + 2].isWhitespace()) {
                    val close = findClose(src, i + 2, "**", true)
                    if (close > i + 2 && !src[close - 1].isWhitespace()) {
                        val s = cp
                        parse(src.substring(i + 2, close))
                        if (cp > s) spans += Span(t = "bold", s = s, e = cp)
                        i = close + 2
                        continue
                    }
                }
                if (src[i] == '*' && i + 1 < src.length && src[i + 1] != '*' && !src[i + 1].isWhitespace()) {
                    val close = findClose(src, i + 1, "*", false)
                    if (close > i + 1 && !src[close - 1].isWhitespace()) {
                        val s = cp
                        parse(src.substring(i + 1, close))
                        if (cp > s) spans += Span(t = "italic", s = s, e = cp)
                        i = close + 1
                        continue
                    }
                }
                if (src[i] == '_' && i + 1 < src.length && src[i + 1] != '_' && !src[i + 1].isWhitespace() &&
                    (i == 0 || !isWordChar(src[i - 1]))
                ) {
                    val close = findClose(src, i + 1, "_", false)
                    if (close > i + 1 && !src[close - 1].isWhitespace() && src[close - 1] != '_' &&
                        (close + 1 >= src.length || !isWordChar(src[close + 1]))
                    ) {
                        val s = cp
                        parse(src.substring(i + 1, close))
                        if (cp > s) spans += Span(t = "underline", s = s, e = cp)
                        i = close + 1
                        continue
                    }
                }
                val pair = when {
                    src.startsWith("~~", i) -> "~~" to "strike"
                    src.startsWith("||", i) -> "||" to "spoiler"
                    else -> null
                }
                if (pair != null && i + 2 < src.length && src[i + 2] != pair.first[0]) {
                    val close = findClose(src, i + 2, pair.first, true)
                    if (close > i + 2) {
                        val s = cp
                        parse(src.substring(i + 2, close))
                        if (cp > s) spans += Span(t = pair.second, s = s, e = cp)
                        i = close + 2
                        continue
                    }
                }
                if (src[i].isHighSurrogate() && i + 1 < src.length) {
                    buf.append(src[i]).append(src[i + 1])
                    cp += 1
                    i += 2
                } else {
                    buf.append(src[i])
                    cp += 1
                    i += 1
                }
            }
        }

        parse(input)
        return buf.toString() to spans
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
                    f.isVideo -> if (m.files.size > 1) "${m.files.size} videos" else "Video"
                    f.isAudio -> "Audio"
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
    enum class Style { Bold, Italic, Underline, Strike, Spoiler, Code, CodeBlock, Link, Mention }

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
                "underline" -> Style.Underline
                "strike" -> Style.Strike
                "spoiler" -> Style.Spoiler
                "code" -> Style.Code
                "codeblock" -> Style.CodeBlock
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
