package com.amolven.homewren.core

import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.OwnStatus
import com.amolven.homewren.core.state.Presence
import com.amolven.homewren.core.state.PresenceInfo
import com.amolven.homewren.core.state.PresenceState
import com.amolven.homewren.core.state.PushPayload
import com.amolven.homewren.core.state.StatusExpiry
import com.amolven.homewren.core.text.DateNames
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Presence (§6.12): parsing, the store's book, who has presence, the words, expiry times and do not disturb. */
class PresenceTest {
    private val domain = "home.example"

    private fun store(): ChatStore = ChatStore { 1_800_000_000_000L }.apply {
        setIdentity(User(addr = "alice", displayName = "Alice"), "d_1", Discovery(hfcp = "0.1", domain = domain))
    }

    private fun event(json: String): Event = Hfcp.json.decodeFromString(Event.serializer(), json)

    private val snapshot = """
        {"type":"presence.snapshot","conv":null,"at":"2027-01-15T08:00:00Z","data":{
          "people":[{"addr":"bob","state":"online","mobile":true},{"addr":"charlie","state":"idle"},
                    {"addr":"dave@home.example","state":"dnd"},{"addr":"*discord/alice","state":"online"}],
          "me":{"addr":"alice","state":"online","status":"auto","until":null}}}
    """.trimIndent()

    @Test
    fun `a snapshot fills the book, and people not in it are offline`() {
        val s = store()
        assertNull(s.presenceOf("bob"), "nothing before the server has said")
        s.applyEphemeral(event(snapshot))
        assertEquals(PresenceState.Mobile, s.presenceOf("bob"))
        assertEquals(PresenceState.Away, s.presenceOf("charlie@home.example"))
        assertEquals(PresenceState.Dnd, s.presenceOf("dave"))
        assertEquals(PresenceState.Offline, s.presenceOf("erin"))
        assertEquals(PresenceState.Online, s.presenceOf("alice"))
        assertEquals("auto", s.presence.me?.status)
    }

    @Test
    fun `events change one person, and a new snapshot replaces everything`() {
        val s = store()
        s.applyEphemeral(event(snapshot))
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"bob","state":"offline"}}"""))
        assertEquals(PresenceState.Offline, s.presenceOf("bob"))
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"charlie","state":"online"}}"""))
        assertEquals(PresenceState.Online, s.presenceOf("charlie"))
        // Mine carries my status; a plain one keeps what I had.
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"alice","state":"dnd","status":"dnd","until":"2027-01-15T14:30:00Z"}}"""))
        assertEquals("dnd", s.presence.me?.status)
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"alice","state":"dnd"}}"""))
        assertEquals("2027-01-15T14:30:00Z", s.presence.me?.until)
        s.applyEphemeral(event("""{"type":"presence.snapshot","data":{"people":[{"addr":"dave","state":"online"}]}}"""))
        assertEquals(PresenceState.Offline, s.presenceOf("charlie"))
        assertEquals(PresenceState.Online, s.presenceOf("dave"))
    }

    @Test
    fun `mobile counts only with online`() {
        assertEquals(PresenceState.Away, PresenceState.of(PresenceInfo("bob", "idle", mobile = true)))
        assertEquals(PresenceState.Mobile, PresenceState.of(PresenceInfo("bob", "online", mobile = true)))
        assertEquals(PresenceState.Offline, PresenceState.of(null))
        assertEquals(PresenceState.Offline, PresenceState.of(PresenceInfo("bob", "something-new")))
    }

    @Test
    fun `only people on this server and my own bridges have presence`() {
        fun has(addr: String, kind: String = "person", network: String? = null) = Presence.has(addr, kind, network, me = "alice", domain = domain)
        assertTrue(has("bob"))
        assertTrue(has("bob@home.example"))
        assertTrue(has("*discord/alice"), "my own bridge: online while it runs")
        assertTrue(has("*discord/alice@home.example"))
        assertFalse(has("*discord/bob"), "someone else's bridge")
        assertFalse(has("discord/123456", kind = "bridged"))
        assertFalse(has("matrix/bob:matrix.org"))
        assertFalse(has("helper", kind = "bot"))
        assertFalse(has("frank@jabber.org"), "another server")
        assertFalse(has("frank@other.example", network = "hfcp"))
        assertFalse(has("xmpp:frank@jabber.org"))
        assertFalse(has("bob", network = "xmpp"))
        // A store says null (draw nothing) for them, even after a snapshot.
        val s = store()
        s.applyEphemeral(event(snapshot))
        assertNull(s.presenceOf("helper", kind = "bot"))
        assertNull(s.presenceOf("discord/123", kind = "bridged"))
        assertEquals(PresenceState.Online, s.presenceOf("*discord/alice"))
    }

    @Test
    fun `people on other HFCP servers show what their server reported, and nothing when unknown`() {
        val s = store()
        s.applyEphemeral(event(snapshot))
        assertNull(s.presenceOf("bob@b.example", network = "hfcp"), "never offline: nobody said")
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"bob@b.example","state":"dnd"}}"""))
        assertEquals(PresenceState.Dnd, s.presenceOf("bob@b.example", network = "hfcp"))
        assertEquals(PresenceState.Dnd, s.presenceOf("bob@b.example"))
        assertNull(s.presenceOf("bob@b.example", network = "xmpp"))
        assertNull(s.presenceOf("xmpp:bob@b.example"))
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"bob@b.example","state":"offline"}}"""))
        assertNull(s.presenceOf("bob@b.example", network = "hfcp"))
    }

    @Test
    fun `status sharing says where, why not, and an unknown lock reads as red`() {
        val s = Hfcp.json.decodeFromString(
            com.amolven.homewren.core.state.StatusSharing.serializer(),
            """{"enabled":true,"connections":[{"kind":"hfcp","name":"b.example","level":"secure","shared":true},
               {"kind":"bridge","name":"Matrix","net":"matrix","level":"platform","shared":true},
               {"kind":"bridge","name":"Discord","net":"discord","level":"mauve","shared":false,"why":"Its lock is red."}]}""",
        )
        assertEquals(listOf("Shown to people there you have a chat with.", "Shown on your account there.", "Not shown. Its lock is red."), s.connections.map { it.note })
        assertEquals(com.amolven.homewren.core.net.ConvLevel.Compromised, s.connections[2].lock)
    }

    @Test
    fun `bridged people show what their bridge reported, and nothing when unknown`() {
        assertTrue(Presence.bridgedPerson("matrix/bob:example.org"))
        assertTrue(Presence.bridgedPerson("discord/80351110224678912", kind = "bridged"))
        assertTrue(Presence.bridgedPerson("matrix/bob:example.org@home.example", domain = domain))
        assertFalse(Presence.bridgedPerson("*matrix/alice", domain = domain), "a bridge's own user is not a bridged person")
        assertFalse(Presence.bridgedPerson("bob"))
        assertFalse(Presence.bridgedPerson(null))
        val s = store()
        assertNull(s.presenceOf("matrix/bob:example.org", kind = "bridged"), "nothing before the server has said")
        s.applyEphemeral(
            event(
                """{"type":"presence.snapshot","data":{"people":[{"addr":"bob","state":"online"},
                   {"addr":"matrix/bob:example.org","state":"online"},{"addr":"discord/42@home.example","state":"idle"}],
                   "me":{"addr":"alice","state":"online","status":"auto"}}}""",
            ),
        )
        // Known: the usual shapes, whichever form of the address arrives, with or without the network's code as `network`.
        assertEquals(PresenceState.Online, s.presenceOf("matrix/bob:example.org", kind = "bridged"))
        assertEquals(PresenceState.Online, s.presenceOf("matrix/bob:example.org@home.example", kind = "bridged", network = "matrix"))
        assertEquals(PresenceState.Away, s.presenceOf("discord/42", kind = "bridged"))
        // Unknown is nothing, not offline (a person here who isn't listed is offline).
        assertNull(s.presenceOf("matrix/carol:example.org", kind = "bridged"))
        assertEquals(PresenceState.Offline, s.presenceOf("erin"))
        // Events: dnd and mobile as for anyone; offline (or the bridge's report expiring) goes back to nothing.
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"matrix/carol:example.org","state":"online","mobile":true}}"""))
        assertEquals(PresenceState.Mobile, s.presenceOf("matrix/carol:example.org", kind = "bridged"))
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"matrix/bob:example.org","state":"dnd"}}"""))
        assertEquals(PresenceState.Dnd, s.presenceOf("matrix/bob:example.org", kind = "bridged"))
        s.applyEphemeral(event("""{"type":"presence","data":{"addr":"matrix/bob:example.org","state":"offline"}}"""))
        assertNull(s.presenceOf("matrix/bob:example.org", kind = "bridged"))
        // A new snapshot without them: unknown again.
        s.applyEphemeral(event("""{"type":"presence.snapshot","data":{"people":[]}}"""))
        assertNull(s.presenceOf("matrix/carol:example.org", kind = "bridged"))
    }

    @Test
    fun `people lists hold people and bots only`() {
        assertTrue(Bridges.inPeopleLists("bob", "person"))
        assertTrue(Bridges.inPeopleLists("helper", "bot"))
        assertFalse(Bridges.inPeopleLists("*discord/alice", "person"))
        assertFalse(Bridges.inPeopleLists("discord/123", "bridged"))
        assertFalse(Bridges.inPeopleLists("matrix/bob:matrix.org", "person"))
    }

    @Test
    fun `labels`() {
        assertEquals("Bob, online", Presence.describe("Bob", PresenceState.Online))
        assertEquals("Bob, online on phone", Presence.describe("Bob", PresenceState.Mobile))
        assertEquals("Bob, away", Presence.describe("Bob", PresenceState.Away))
        assertEquals("Bob, do not disturb", Presence.describe("Bob", PresenceState.Dnd))
        assertEquals("Bob, offline", Presence.describe("Bob", PresenceState.Offline))
        assertEquals("Discord", Presence.describe("Discord", null))
        assertEquals(PresenceState.Offline, OwnStatus.Invisible.shows)
        assertEquals("idle", OwnStatus.Away.wire)
    }

    @Test
    fun `expiry choices, and until tomorrow is the next 08 00 here`() {
        val zone = TimeZone.of("Europe/Berlin") // UTC+1 in January
        val now = Instant.parse("2027-01-15T13:00:00Z") // 14:00 in Berlin
        assertEquals(Instant.parse("2027-01-15T13:30:00Z"), Presence.expiryAt(StatusExpiry.HalfHour, now, zone))
        assertEquals(Instant.parse("2027-01-15T14:00:00Z"), Presence.expiryAt(StatusExpiry.Hour, now, zone))
        assertEquals(Instant.parse("2027-01-15T21:00:00Z"), Presence.expiryAt(StatusExpiry.EightHours, now, zone))
        assertNull(Presence.expiryAt(StatusExpiry.Never, now, zone))
        assertEquals(Instant.parse("2027-01-16T07:00:00Z"), Presence.expiryAt(StatusExpiry.Tomorrow, now, zone))
        // Small hours: the coming 08:00 is still today.
        val night = Instant.parse("2027-01-15T01:00:00Z") // 02:00 in Berlin
        assertEquals(Instant.parse("2027-01-15T07:00:00Z"), Presence.expiryAt(StatusExpiry.Tomorrow, night, zone))
        // The words.
        val n = DateNames.English
        assertEquals("until 14:30", Presence.untilText(Instant.parse("2027-01-15T13:30:00Z"), now, zone, n, use24 = true))
        assertEquals("until 2:30 PM", Presence.untilText(Instant.parse("2027-01-15T13:30:00Z"), now, zone, n, use24 = false))
        assertEquals("until tomorrow 08:00", Presence.untilText(Instant.parse("2027-01-16T07:00:00Z"), now, zone, n, use24 = true))
        assertEquals("until Mon 08:00", Presence.untilText(Instant.parse("2027-01-18T07:00:00Z"), now, zone, n, use24 = true))
        // The line under your name.
        assertEquals("Do not disturb · until 14:30", Presence.statusLine(PresenceInfo("alice", "dnd", status = "dnd", until = "2027-01-15T13:30:00Z"), now, zone, n))
        assertEquals("Invisible", Presence.statusLine(PresenceInfo("alice", "offline", status = "invisible"), now, zone, n))
        assertEquals("Online on phone", Presence.statusLine(PresenceInfo("alice", "online", mobile = true, status = "auto"), now, zone, n))
        assertEquals("Away", Presence.statusLine(PresenceInfo("alice", "idle", status = "idle", until = "2027-01-15T12:00:00Z"), now, zone, n))
    }

    @Test
    fun `do not disturb from my status or my state, until it expires`() {
        val now = Instant.parse("2027-01-15T13:00:00Z")
        assertFalse(Presence.quiet(null, now))
        assertFalse(Presence.quiet(PresenceInfo("alice", "online", status = "auto"), now))
        assertTrue(Presence.quiet(PresenceInfo("alice", "dnd", status = "auto"), now), "dnd from another device (an XMPP app)")
        assertTrue(Presence.quiet(PresenceInfo("alice", "online", status = "dnd"), now))
        assertTrue(Presence.quiet(PresenceInfo("alice", "online", status = "dnd", until = "2027-01-15T14:00:00Z"), now))
        assertFalse(Presence.quiet(PresenceInfo("alice", "online", status = "dnd", until = "2027-01-15T12:00:00Z"), now), "expired")
        assertEquals(OwnStatus.Auto, Presence.ownStatus(PresenceInfo("alice", status = "idle", until = "2027-01-15T12:00:00Z"), now))
        val s = store()
        s.setMyPresence(PresenceInfo("alice", "dnd", status = "dnd"))
        assertTrue(s.quiet(now))
    }

    @Test
    fun `quiet pushes`() {
        assertTrue(PushPayload.parse("""{"v":1,"type":"msg","conv":"c_1","id":"m_1","n":4,"quiet":true}""")!!.quiet)
        val call = PushPayload.parse("""{"v":1,"type":"call","conv":"c_1","call":"k_1","kind":"video"}""")!!
        assertFalse(call.quiet)
        assertEquals("k_1", call.call)
        assertNull(PushPayload.parse("not json"))
    }

    @Test
    fun `active means in front, screen on and touched within ten minutes`() {
        val t = 1_000_000_000L
        assertTrue(Presence.active(foreground = true, screenOn = true, lastInput = t - 60_000, now = t))
        assertFalse(Presence.active(foreground = false, screenOn = true, lastInput = t, now = t))
        assertFalse(Presence.active(foreground = true, screenOn = false, lastInput = t, now = t))
        assertFalse(Presence.active(foreground = true, screenOn = true, lastInput = t - Presence.IDLE_MS, now = t))
    }
}
