package com.amolven.homewren.core

import com.amolven.homewren.core.api.Body
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.From
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.api.Span
import com.amolven.homewren.core.api.Ts
import com.amolven.homewren.core.state.Addresses
import com.amolven.homewren.core.text.Texts
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.core.text.DateNames
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Addresses (§3.2), finding a server (§4), message text (§6.5) and the chat's time labels. */
class RulesTest {
    @Test
    fun `addresses canonicalise with the server's domain`() {
        val withDomain = Addresses("Home.Example")
        assertEquals("alice@home.example", withDomain.canon("Alice"))
        assertEquals("alice@home.example", withDomain.canon("alice@home.example"))
        assertTrue(withDomain.same("alice", "alice@HOME.example"))
        assertFalse(withDomain.same("alice", "alice@other.example"))
        assertFalse(withDomain.same("", ""))

        val local = Addresses(null)
        assertEquals("alice", local.canon("ALICE"))
        assertTrue(local.same("alice", "Alice"))
        assertFalse(local.same("alice", "alice@home.example"))
        assertEquals("alice", Addresses.localpart("alice@home.example"))
    }

    @Test
    fun `a bare server address means https, never http`() {
        assertEquals("https://chat.home.example", ServerAddress.parse("chat.home.example")?.origin)
        assertEquals("https://chat.home.example:8443", ServerAddress.parse(" chat.home.example:8443/ ")?.origin)
        assertEquals("https://chat.home.example", ServerAddress.parse("https://Chat.Home.Example:443/some/path")?.origin)
        assertEquals("http://192.168.1.10:8090", ServerAddress.parse("http://192.168.1.10:8090")?.origin)
        assertTrue(ServerAddress.parse("http://localhost:8090")!!.plainHttp)
        assertFalse(ServerAddress.parse("localhost:8090")!!.plainHttp)
        assertNull(ServerAddress.parse(""))
        assertNull(ServerAddress.parse("ftp://chat.home.example"))
        assertNull(ServerAddress.parse("chat home"))
        assertNull(ServerAddress.parse("https://user@chat.home.example"))
        assertEquals("chat.home.example:8443", ServerAddress.parse("chat.home.example:8443")?.host)
    }

    @Test
    fun `the WebSocket is api with ws or wss, plus ws`() {
        assertEquals("wss://chat.home.example/v1/ws", ServerAddress.webSocketUrl("https://chat.home.example/v1"))
        assertEquals("ws://localhost:8090/v1/ws", ServerAddress.webSocketUrl("http://localhost:8090/v1/"))
    }

    @Test
    fun `a relative api is resolved against the server`() {
        val s = ServerAddress.parse("chat.home.example")!!
        assertEquals("https://chat.home.example/v1", HfcpApi.resolveApi(s, "/v1"))
        assertEquals("https://chat.home.example/v1", HfcpApi.resolveApi(s, ""))
        assertEquals("https://api.home.example/v1", HfcpApi.resolveApi(s, "https://api.home.example/v1/"))
    }

    @Test
    fun `links are found in typed text, counted in code points`() {
        val text = "🙂 see https://example.com/a?b=1. and mailto:x@y.z"
        val spans = Texts.linkSpans(text)
        assertEquals(2, spans.size)
        assertEquals("https://example.com/a?b=1", spans[0].href)
        assertEquals(6, spans[0].s) // the emoji is one code point (two UTF-16 units)
        assertEquals(6 + "https://example.com/a?b=1".length, spans[0].e)
        assertEquals("mailto:x@y.z", spans[1].href)
        assertTrue(Texts.linkSpans("javascript:alert(1) ftp://x").isEmpty())
    }

    @Test
    fun `spans become segments in UTF-16 indices, unsafe links dropped`() {
        val body = Body("👨‍👩‍👧 bold link", listOf(
            Span("bold", 6, 10),
            Span("link", 11, 15, href = "https://example.com"),
            Span("link", 0, 2, href = "javascript:x"),
            Span("italic", 99, 120),
        ))
        val segs = Texts.segments(body)
        val text = body.text
        assertEquals(text, segs.joinToString("") { text.substring(it.start, it.end) })
        val bold = segs.single { Texts.Style.Bold in it.styles }
        assertEquals("bold", text.substring(bold.start, bold.end))
        val link = segs.single { Texts.Style.Link in it.styles }
        assertEquals("link", text.substring(link.start, link.end))
        assertEquals("https://example.com", link.href)
        assertEquals(listOf(Texts.Segment(0, 5, emptySet())), Texts.segments(Body("plain")))
    }

    private fun msg(type: String = Message.TYPE_TEXT, body: String? = null, files: List<FileRef> = emptyList(), deleted: Boolean = false,
                    fallback: String? = null, call: Call? = null) =
        Message(id = "m", conv = "c", n = 1, from = From("bob"), ts = Ts(recv = "2026-12-14T19:00:00Z"), type = type,
            body = body?.let { Body(it) }, files = files, deleted = deleted, fallback = fallback, call = call)

    @Test
    fun `previews for the list, notifications and quotes`() {
        assertEquals("Hi", Texts.preview(msg(body = "Hi")))
        assertEquals("Message deleted", Texts.preview(msg(body = "Hi", deleted = true)))
        assertEquals("Photo", Texts.preview(msg(Message.TYPE_FILE, files = listOf(FileRef("sha256:a", mime = "image/jpeg")))))
        assertEquals("2 photos", Texts.preview(msg(Message.TYPE_FILE, files = listOf(FileRef("sha256:a", mime = "image/png"), FileRef("sha256:b", mime = "image/png")))))
        assertEquals("report.pdf", Texts.preview(msg(Message.TYPE_FILE, files = listOf(FileRef("sha256:a", mime = "application/pdf", name = "report.pdf")))))
        assertEquals("Look", Texts.preview(msg(Message.TYPE_FILE, body = "Look", files = listOf(FileRef("sha256:a")))))
        assertEquals("A poll: lunch?", Texts.preview(msg("org.example.poll", fallback = "A poll: lunch?")))
    }

    @Test
    fun `call log wording`() {
        val missed = msg(Message.TYPE_CALL, fallback = "Missed voice call", call = Call(kind = "audio", by = "bob", endReason = "missed"))
        assertEquals("Missed voice call", Texts.preview(missed))
        assertTrue(Calls.line(missed) { false }.missed)
        val long = msg(Message.TYPE_CALL, call = Call(kind = "video", endReason = "hangup", startedAt = "2026-12-14T19:00:00Z",
            answeredAt = "2026-12-14T19:00:05Z", endedAt = "2026-12-14T19:12:30Z"))
        assertEquals("Video call · 12 min", Texts.preview(long))
        assertFalse(Calls.line(long) { false }.missed)
        assertEquals("Video call · 12 min", Texts.preview(msg(Message.TYPE_CALL, fallback = "Video call · 12 min")))
        assertEquals("1 h 5 min", Times.duration(65))
    }

    @Test
    fun `initials and sizes`() {
        assertEquals("AR", Texts.initials("Asha Rao"))
        assertEquals("D", Texts.initials("dad"))
        assertEquals("AK", Texts.initials("  Asha  Devi Kumar "))
        assertEquals("?", Texts.initials(""))
        assertEquals("179 KB", Texts.bytes(183_224))
        assertEquals("1.4 MB", Texts.bytes(1_468_006))
    }

    @Test
    fun `time labels`() {
        val zone = TimeZone.of("Asia/Kolkata")
        val now = Instant.parse("2026-12-14T12:00:00Z") // 17:30 there
        val l = DateNames.English
        assertEquals("Today 14:02", Times.separator(Instant.parse("2026-12-14T08:32:00Z"), now, zone, l, use24 = true))
        assertEquals("Yesterday 09:10", Times.separator(Instant.parse("2026-12-13T03:40:00Z"), now, zone, l, use24 = true))
        assertEquals("Wednesday 18:30", Times.separator(Instant.parse("2026-12-09T13:00:00Z"), now, zone, l, use24 = true))
        assertTrue(Times.separator(Instant.parse("2026-09-07T13:00:00Z"), now, zone, l, use24 = true).startsWith("Mon, 7 Sep"))
        assertEquals("7 Dec 2025 18:30", Times.separator(Instant.parse("2025-12-07T13:00:00Z"), now, zone, l, use24 = true))
        assertEquals("14:02", Times.listTime(Instant.parse("2026-12-14T08:32:00Z"), now, zone, l, use24 = true))
        assertEquals("Wed", Times.listTime(Instant.parse("2026-12-09T13:00:00Z"), now, zone, l, use24 = true))
        assertEquals(Instant.parse("2026-12-14T19:02:11.284Z"), Times.parse("2026-12-14T19:02:11.284Z"))
        assertEquals(Instant.parse("2026-12-14T13:32:11Z"), Times.parse("2026-12-14T19:02:11+05:30"))
        assertNull(Times.parse("yesterday"))
    }
}
