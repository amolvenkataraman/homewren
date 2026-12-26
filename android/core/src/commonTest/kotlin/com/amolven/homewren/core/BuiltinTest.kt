package com.amolven.homewren.core

import com.amolven.homewren.core.api.AdminUser
import com.amolven.homewren.core.api.Bridge
import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.Builtin
import com.amolven.homewren.core.api.BuiltinAdmin
import com.amolven.homewren.core.api.BuiltinAnswer
import com.amolven.homewren.core.api.BuiltinInfo
import com.amolven.homewren.core.api.BuiltinMode
import com.amolven.homewren.core.api.BuiltinOffer
import com.amolven.homewren.core.api.BuiltinTone
import com.amolven.homewren.core.api.BuiltinWorker
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.HfcpNetworkException
import com.amolven.homewren.core.api.ReachedHost
import kotlinx.serialization.builtins.ListSerializer
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Built-in bridges (spec §10.10): the server's answers, the states in words, the forms' checks, the admin's limits. */
class BuiltinTest {
    private fun bridge(state: String, device: String? = "HOMEWRENEV1", note: String? = null, approval: Boolean = false, disabled: Boolean = false, verified: Boolean = false) =
        Bridge(
            id = "b_mx", net = "matrix", name = "Matrix", user = "*matrix/alice", federated = true, needsApproval = approval, disabled = disabled,
            builtin = BuiltinInfo("matrix", "@alice:example.org", "https://matrix.example.org", device, state, note, verified),
        )

    @Test
    fun `me bridges builtin parses, with and without a bridge`() {
        val json = """[
          {"net":"matrix","name":"Matrix","federated":true,"about":"Your own Matrix account, run by this server.","available":true,
           "bridge":{"id":"b_1","net":"matrix","name":"Matrix","owner":"alice","user":"*matrix/alice","federated":true,
             "reaches":[{"host":"example.org","category":null,"action":null,"level":null}],"features":["edit"],"level":"platform",
             "relays_household":false,"disabled":false,"allow_refused":false,"needs_approval":false,"created_at":"2026-12-01T10:00:00Z",
             "transport":"http","connected":true,
             "builtin":{"module":"matrix","account":"@alice:example.org","server":"https://matrix.example.org","device":"ABCDEF","state":"running","verified":true}}},
          {"net":"other","name":"Other","federated":false,"about":"","available":false,"why":"An admin hasn't turned on the built-in Other bridge for you.","bridge":null}
        ]"""
        val list = Hfcp.json.decodeFromString(ListSerializer(BuiltinOffer.serializer()), json)
        assertEquals(2, list.size)
        val b = list[0].bridge!!
        assertTrue(Builtin.isBuiltin(b))
        assertEquals("@alice:example.org", b.builtin!!.account)
        assertEquals("running", Builtin.state(b))
        assertTrue(b.builtin!!.verified)
        assertTrue(Bridges.running(b, null))
        assertFalse(list[1].available)
        assertNull(list[1].bridge)
        assertEquals("Matrix (built in)", Builtin.title(list[0]))
        // A bridge that isn't built in has no `builtin`, and keeps its token and hosts.
        val ext = Hfcp.json.decodeFromString(Bridge.serializer(), """{"id":"b_2","net":"discord","name":"Discord"}""")
        assertNull(ext.builtin)
        assertTrue(Builtin.canReissueToken(ext))
        assertTrue(Builtin.canEditReaches(ext))
        assertFalse(Builtin.canReissueToken(b))
        assertFalse(Builtin.canEditReaches(b))
    }

    @Test
    fun `a new bridge's account, server and device may be null`() {
        val a = Hfcp.json.decodeFromString(
            BuiltinAnswer.serializer(),
            """{"bridge":{"id":"b_1","net":"matrix","needs_approval":true,"reaches":[{"host":"matrix.org","category":"platforms","action":"refuse","level":"middleman"}],
               "builtin":{"module":"matrix","account":"@alice:matrix.org","server":null,"device":null,"state":"pending","verified":false}}}""",
        )
        assertNull(a.warning)
        assertNull(a.bridge.builtin!!.device)
        assertEquals("pending", Builtin.state(a.bridge))
        assertFalse(Builtin.loggedIn(a.bridge))
        assertEquals("matrix.org is a company HFCP refuses, so an admin has to approve this bridge before it works.", Builtin.approvalLine(a.bridge))
        val w = Hfcp.json.decodeFromString(BuiltinAnswer.serializer(), """{"bridge":{"id":"b_1","net":"matrix"},"warning":"Logged in, but unverified."}""")
        assertEquals("Logged in, but unverified.", w.warning)
    }

    @Test
    fun `states read as sentences, the server's note first`() {
        assertEquals("Running. Your Matrix chats come in here.", Builtin.stateLine(bridge("running")))
        assertEquals("Connecting to Matrix…", Builtin.stateLine(bridge("starting")))
        assertEquals("Logged out. Log in to get your Matrix messages here.", Builtin.stateLine(bridge("logged_out", device = null)))
        assertEquals("Paused on the server after repeated problems. An admin can restart it.", Builtin.stateLine(bridge("paused")))
        assertEquals("Paused. Nothing comes in or goes out until it is resumed.", Builtin.stateLine(bridge("paused", disabled = true)))
        assertEquals("Waiting for an admin to approve it.", Builtin.stateLine(bridge("logged_out", approval = true)))
        assertTrue(Builtin.stateLine(bridge("off")).startsWith("An admin turned Matrix off for you."))
        assertEquals("The homeserver refused the token.", Builtin.stateLine(bridge("error", note = "the homeserver refused the token")))
        assertEquals("Logged out", Builtin.stateLabel(bridge("logged_out", device = null)))
        assertEquals(BuiltinTone.Good, Builtin.tone(bridge("running")))
        assertEquals(BuiltinTone.Busy, Builtin.tone(bridge("starting")))
        assertEquals(BuiltinTone.Bad, Builtin.tone(bridge("error")))
        assertEquals(BuiltinTone.Attention, Builtin.tone(bridge("paused")))
        // Log in vs Log in again; Log out only with a device.
        assertTrue(Builtin.needsLogin(bridge("logged_out", device = null)))
        assertTrue(Builtin.needsLogin(bridge("error")))
        assertFalse(Builtin.needsLogin(bridge("running")))
        assertTrue(Builtin.loggedIn(bridge("running")))
        assertFalse(Builtin.loggedIn(bridge("logged_out", device = null)))
        // Not running unless the server says running.
        assertFalse(Bridges.running(bridge("starting"), null))
        assertFalse(Bridges.running(bridge("running", disabled = true), null))
    }

    @Test
    fun `the form checks the Matrix ID and the homeserver`() {
        assertEquals("@alice:example.org", Builtin.matrixAccount("@alice:example.org"))
        assertEquals("@alice:example.org", Builtin.matrixAccount("  alice:example.org "))
        assertEquals("@bob:matrix.example.org:8448", Builtin.matrixAccount("@bob:matrix.example.org:8448"))
        assertNull(Builtin.matrixAccount(""))
        assertNull(Builtin.matrixAccount("alice"))
        assertNull(Builtin.matrixAccount("@alice:"))
        assertNull(Builtin.matrixAccount("@:example.org"))
        assertNull(Builtin.matrixAccount("@alice smith:example.org"))
        assertNull(Builtin.homeserverError(""))
        assertNull(Builtin.homeserverError("https://matrix.example.org"))
        assertNull(Builtin.homeserverError("HTTPS://matrix.example.org/"))
        assertEquals("The homeserver address must start with https://.", Builtin.homeserverError("http://matrix.example.org"))
        assertEquals("The homeserver address must start with https://.", Builtin.homeserverError("matrix.example.org"))
        assertEquals("Type the homeserver's address, like https://matrix.example.org.", Builtin.homeserverError("https://"))
    }

    @Test
    fun `login errors in the person's words`() {
        assertEquals("Wrong password.", Builtin.loginError(HfcpException(400, "bridge.login", "wrong password")))
        assertEquals("Matrix didn’t accept that password.", Builtin.loginError(HfcpException(400, "bridge.login", "The server answered with an error (400).")))
        assertEquals("Can’t reach the server.", Builtin.loginError(HfcpNetworkException("offline")))
        assertEquals(
            "matrix.org is on HFCP's refused list",
            Builtin.loginError(HfcpException(403, "transport.third_party", "matrix.org is on HFCP's refused list")),
        )
    }

    @Test
    fun `admin entries parse, and the patch sends only what changed`() {
        val json = """[{"net":"matrix","name":"Matrix","federated":true,"about":"…","mode":"chosen",
            "people":[{"addr":"bob","display_name":"Bob"}],"catchup_max_age":259200,"catchup_max_events":1000,
            "worker":{"state":"paused","restarts":5,"note":"crashed 5 times in 10 minutes","since":"2026-12-15T09:00:00Z"},"bridges":2}]"""
        val e = Hfcp.json.decodeFromString(ListSerializer(BuiltinAdmin.serializer()), json).single()
        assertEquals(BuiltinMode.Chosen, BuiltinMode.of(e.mode))
        assertEquals("Bob", e.people.single().displayName)
        assertEquals(72, Builtin.hoursOf(e.catchupMaxAge))
        assertTrue(Builtin.canRestart(e.worker))
        assertEquals("Paused after repeated crashes · 5 restarts", Builtin.workerLine(e.worker))
        assertNull(e.unavailable)
        val idle = Hfcp.json.decodeFromString(BuiltinAdmin.serializer(), """{"net":"matrix","worker":null,"unavailable":"No data directory."}""")
        assertEquals(BuiltinMode.Off, BuiltinMode.of(idle.mode))
        assertEquals(Builtin.DEFAULT_AGE, idle.catchupMaxAge)
        assertFalse(Builtin.canRestart(idle.worker))
        assertEquals("Not started", Builtin.workerLine(idle.worker))
        assertEquals("Running", Builtin.workerLine(BuiltinWorker("running")))
        assertEquals("Starting… · 1 restart", Builtin.workerLine(BuiltinWorker("starting", restarts = 1)))
        assertEquals(BuiltinMode.Everyone, BuiltinMode.of("everyone"))

        assertEquals("""{"mode":"everyone"}""", HfcpApi.builtinPatch(mode = "everyone").toString())
        assertEquals("""{"people":["bob","charlie"]}""", HfcpApi.builtinPatch(people = listOf("bob", "charlie")).toString())
        assertEquals("""{"catchup_max_age":0,"catchup_max_events":500}""", HfcpApi.builtinPatch(catchupMaxAge = 0, catchupMaxEvents = 500).toString())
    }

    @Test
    fun `catch-up limits as an admin types them`() {
        assertEquals(0, Builtin.parseHours("0"))
        assertEquals(720, Builtin.parseHours(" 720 "))
        assertNull(Builtin.parseHours("721"))
        assertNull(Builtin.parseHours("-1"))
        assertNull(Builtin.parseHours(""))
        assertNull(Builtin.parseHours("2.5"))
        assertEquals(10_000, Builtin.parseEvents("10,000"))
        assertEquals(0, Builtin.parseEvents("0"))
        assertNull(Builtin.parseEvents("10001"))
        assertEquals(2_592_000, Builtin.secondsOf(720))
        assertEquals(1, Builtin.hoursOf(3600))
        assertEquals(1, Builtin.hoursOf(2000), "rounded to the nearest hour")
        val e = BuiltinAdmin("matrix")
        assertEquals("After a gap, missed messages up to 3 days back are fetched, at most 1000 messages a chat.", Builtin.catchupLine(e))
        assertEquals("Catching up is off: after a gap, chats only say that messages were missed.", Builtin.catchupLine(e.copy(catchupMaxAge = 0)))
        assertEquals("After a gap, missed messages up to 5 hours back are fetched, at most 1 message a chat.", Builtin.catchupLine(e.copy(catchupMaxAge = 18_000, catchupMaxEvents = 1)))
        assertEquals("Nobody has set it up yet.", Builtin.countLine(0))
        assertEquals("1 person has set it up.", Builtin.countLine(1))
        assertEquals("3 people have set it up.", Builtin.countLine(3))
    }

    @Test
    fun `admins choose among people, not bots, bridges or disabled accounts`() {
        val users = listOf(
            AdminUser(addr = "alice", displayName = "Alice", admin = true),
            AdminUser(addr = "bob", displayName = "Bob"),
            AdminUser(addr = "charlie", displayName = "Charlie", disabled = true),
            AdminUser(addr = "helper", displayName = "Helper", kind = "bot"),
            AdminUser(addr = "*matrix/dave", displayName = "Matrix"),
        )
        assertEquals(listOf("alice", "bob"), Builtin.choosable(users).map { it.addr })
    }

    @Test
    fun `a refused host still shows in the approval line`() {
        val b = bridge("pending", device = null, approval = true).copy(
            reaches = listOf(ReachedHost("matrix.org", "platforms", "refuse", "middleman"), ReachedHost("matrix-client.matrix.org", "platforms", "refuse", "middleman")),
        )
        assertEquals(
            "matrix.org, matrix-client.matrix.org are companies HFCP refuses, so an admin has to approve this bridge before it works.",
            Builtin.approvalLine(b),
        )
    }
}
