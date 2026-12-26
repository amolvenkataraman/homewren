package com.amolven.homewren.core

import com.amolven.homewren.core.api.Bridge
import com.amolven.homewren.core.api.BridgeStatus
import com.amolven.homewren.core.api.Bridges
import com.amolven.homewren.core.api.BridgedQuery
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.HfcpNetworkException
import com.amolven.homewren.core.api.LookupResult
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.NewBridge
import com.amolven.homewren.core.api.PortalAdd
import com.amolven.homewren.core.api.ReachedHost
import com.amolven.homewren.core.api.Reaching
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.api.memberNetwork
import com.amolven.homewren.core.api.networks
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.state.Addresses
import com.amolven.homewren.core.state.ChatStore
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** One bridge per person (spec §3.2, §10.1, §10.5); the same cases as the web's test/bridges.test.ts. */
class BridgesTest {
    private fun bridge(net: String, disabled: Boolean = false, approval: Boolean = false, relays: Boolean = false, id: String = "b_$net") =
        Bridge(id = id, net = net, name = net.replaceFirstChar { it.uppercase() }, user = "*$net/alice", disabled = disabled, needsApproval = approval, relaysHousehold = relays)

    @Test
    fun `net slash text is a bridged query, anything else isn't`() {
        assertEquals(BridgedQuery("matrix", "@Bob:matrix.org"), Bridges.parseBridged("  Matrix/@Bob:matrix.org "))
        assertEquals(BridgedQuery("discord", "80351110224678912"), Bridges.parseBridged("discord/80351110224678912"))
        assertEquals(BridgedQuery("whatsapp", "+15551234567"), Bridges.parseBridged("whatsapp/+15551234567"))
        assertEquals(BridgedQuery("matrix", ""), Bridges.parseBridged("matrix/"))
        // The id is opaque: it may hold more slashes.
        assertEquals(BridgedQuery("irc", "libera/bob"), Bridges.parseBridged("irc/libera/bob"))
        assertNull(Bridges.parseBridged("bob"))
        assertNull(Bridges.parseBridged("bob@example.com"))
        assertNull(Bridges.parseBridged("xmpp:bob@example.com"))
        assertNull(Bridges.parseBridged("/bob"))
        assertNull(Bridges.parseBridged("*discord/alice"), "a bridge's own user is never a target")
        assertNull(Bridges.parseBridged("my net/bob"))
        assertNull(Bridges.parseBridged("a".repeat(33) + "/bob"))
    }

    @Test
    fun `the target needs text, at most 200 characters`() {
        assertEquals("matrix/@Bob:matrix.org", Bridges.bridgedTarget("Matrix/@Bob:matrix.org"))
        assertNull(Bridges.bridgedTarget("matrix/"))
        assertNull(Bridges.bridgedTarget("matrix/   "))
        assertEquals("discord/" + "1".repeat(200), Bridges.bridgedTarget("discord/" + "1".repeat(200)))
        assertNull(Bridges.bridgedTarget("discord/" + "1".repeat(201)))
        assertNull(Bridges.bridgedTarget("bob"))
    }

    @Test
    fun `addresses are one path segment`() {
        assertEquals("matrix%2Fbob%3Amatrix.org", Bridges.addrSegment("matrix/bob:matrix.org"))
        assertEquals("whatsapp%2F%2B15551234567", Bridges.addrSegment("whatsapp/+15551234567"))
        assertEquals("%2Adiscord%2Falice", Bridges.addrSegment("*discord/alice"))
        assertEquals("bob%40example.com", Bridges.addrSegment("bob@example.com"))
        assertEquals("c_0193b0c4", Bridges.addrSegment("c_0193b0c4"))
        assertEquals("a%20b%C3%A9", Bridges.addrSegment("a bé"))
        assertEquals("/conversations/c_1/members/matrix%2Fbob%3Amatrix.org", Bridges.memberPath("c_1", "matrix/bob:matrix.org"))
    }

    @Test
    fun `bridged addresses as people read them`() {
        assertTrue(Bridges.isBridgedAddr("matrix/bob:matrix.org"))
        assertTrue(Bridges.isBridgedAddr("*discord/alice"))
        assertFalse(Bridges.isBridgedAddr("alice"))
        assertFalse(Bridges.isBridgedAddr("bob@example.com"))
        assertEquals("matrix/bob:matrix.org", Bridges.addrLine("matrix/bob:matrix.org@home.example", "home.example"))
        assertEquals("@alice", Bridges.addrLine("alice"))
        assertEquals("@frank@jabber.org", Bridges.addrLine("xmpp:frank@jabber.org"))
        assertEquals("discord" to "alice", Bridges.bridgeUserOf("*discord/alice@home.example", "home.example"))
        assertNull(Bridges.bridgeUserOf("discord/alice"))
        assertEquals("Your Discord bridge", Bridges.bridgeUserName("*discord/alice", "alice", "Discord"))
        assertEquals("Your Discord bridge", Bridges.bridgeUserName("*discord/alice@home.example", "alice@home.example", "Discord", domain = "home.example"))
        assertEquals("Bob’s Matrix bridge", Bridges.bridgeUserName("*matrix/bob", "alice", "Matrix", ownerName = "Bob"))
        assertEquals("Dave’s Discord bridge", Bridges.bridgeUserName("*discord/dave", "alice", "Discord"))
        assertNull(Bridges.bridgeUserName("discord/123", "alice", "Discord"))
    }

    @Test
    fun `bridged addresses compare case-insensitively, qualified or not`() {
        val a = Addresses("home.example")
        assertTrue(a.same("matrix/Bob:matrix.org", "matrix/bob:matrix.org@home.example"))
        assertFalse(a.same("matrix/bob@x.org", "matrix/bob@y.org"), "an id's own @ isn't a domain")
        assertEquals("bob:matrix.org", Addresses.localpart("matrix/bob:matrix.org"))
    }

    @Test
    fun `hints come from my bridges`() {
        val mine = listOf(bridge("matrix"), bridge("discord", approval = true), bridge("whatsapp", disabled = true))
        val all = Bridges.hintsFor("", mine)
        assertEquals(listOf("matrix/", "discord/", "whatsapp/"), all.map { it.prefix })
        assertEquals(listOf("matrix/name:server", "discord/user or channel ID", "whatsapp/+number"), all.map { it.example })
        assertEquals(listOf(BridgeStatus.Active, BridgeStatus.Approval, BridgeStatus.Disabled), all.map { it.status })
        assertEquals("Matrix", all[0].label)
        assertEquals(listOf("discord/"), Bridges.hintsFor("disc", mine).map { it.prefix })
        assertEquals(listOf("whatsapp/"), Bridges.hintsFor("WhatsApp", mine).map { it.prefix })
        assertEquals(listOf("matrix/"), Bridges.hintsFor("matrix/", mine).map { it.prefix })
        assertEquals(emptyList(), Bridges.hintsFor("matrix/bob", mine))
        assertEquals(emptyList(), Bridges.hintsFor("d", mine), "one letter is a name, not a network")
        assertEquals(emptyList(), Bridges.hintsFor("dave", mine))
        assertEquals(emptyList(), Bridges.hintsFor("", emptyList()))
        assertEquals(emptyList(), Bridges.hintsFor("", listOf(bridge("matrix").copy(deleted = true))))
        assertEquals("tel/+number", Bridges.hintsFor("", listOf(bridge("tel")))[0].example)
        assertEquals("loop/ID", Bridges.hintsFor("", listOf(bridge("loop")))[0].example)
        assertEquals("Connect a network in Settings › Bridges", Bridges.NO_BRIDGES)
    }

    private fun lookup(json: String) = Hfcp.json.decodeFromString(LookupResult.serializer(), json).options.single()

    @Test
    fun `a lookup option becomes one row`() {
        val ok = Bridges.bridgeRow(lookup(
            """{"addr":"matrix/bob:matrix.org","options":[{"network":"matrix","addr":"matrix/bob:matrix.org","trust":"bridge","level":"compromised",
                "available":true,"preferred":true,"why":"Through your Matrix bridge.",
                "bridge":{"id":"b_1","name":"Matrix","net":"matrix","user":"*matrix/alice","level":"compromised"}}]}""",
        ))
        assertEquals("matrix", ok.net)
        assertEquals("Matrix", ok.label)
        assertEquals("matrix/bob:matrix.org", ok.addr)
        assertEquals("Through your Matrix bridge.", ok.line)
        assertEquals(ConvLevel.Compromised, ok.level)
        assertTrue(ok.available)
        assertNull(ok.code)
        assertFalse(ok.settings)

        val noWhy = Bridges.bridgeRow(lookup("""{"addr":"discord/1","options":[{"network":"discord","addr":"discord/1","trust":"bridge","level":"compromised","available":true}]}"""))
        assertEquals("Through your Discord bridge.", noWhy.line)

        val none = Bridges.bridgeRow(lookup("""{"addr":"whatsapp/+1","options":[{"network":"whatsapp","addr":"whatsapp/+1","trust":"bridge","level":"platform","available":false,"code":"bridge.none"}]}"""))
        assertFalse(none.available)
        assertEquals("bridge.none", none.code)
        assertTrue(none.settings)
        assertEquals("You haven’t connected WhatsApp. Add a WhatsApp bridge in Settings › Bridges.", none.line)

        val pending = Bridges.bridgeRow(lookup("""{"addr":"discord/1","options":[{"network":"discord","addr":"discord/1","available":false,"code":"bridge.pending"}]}"""))
        assertEquals("Your Discord bridge is waiting for an admin to approve it.", pending.line)
        assertEquals(ConvLevel.Platform, pending.level)
        // The server's own codes in our words; anything else in its, as a sentence.
        val offline = Bridges.bridgeRow(lookup("""{"addr":"discord/1","options":[{"network":"discord","addr":"discord/1","available":false,"code":"bridge.offline","why":"your bridge for discord is paused"}]}"""))
        assertEquals("Your Discord bridge is paused.", offline.line)
        assertEquals(
            "You haven’t connected Matrix. Add a Matrix bridge in Settings › Bridges.",
            Bridges.bridgeRow(lookup("""{"addr":"matrix/x","options":[{"network":"matrix","addr":"matrix/x","available":false,"code":"bridge.none","why":"You have no bridge for matrix. Set one up first."}]}""")).line,
        )
        assertEquals(
            "Through your Matrix bridge.",
            Bridges.bridgeRow(lookup("""{"addr":"matrix/x","options":[{"network":"matrix","addr":"matrix/x","available":true,"why":"Through your Matrix bridge: messages leave HFCP for matrix."}]}""")).line,
        )
        assertEquals(
            "Your account can only talk to people here.",
            Bridges.bridgeRow(lookup("""{"addr":"discord/1","options":[{"network":"discord","addr":"discord/1","available":false,"code":"reach.denied","why":"your account can only talk to people here"}]}""")).line,
        )
        assertTrue(offline.settings)
        val denied = Bridges.bridgeRow(lookup("""{"addr":"discord/1","options":[{"network":"discord","addr":"discord/1","available":false,"code":"reach.denied"}]}"""))
        assertEquals("Your account can’t reach other networks. Ask an admin.", denied.line)
        assertFalse(denied.settings)
        assertEquals("Asking your Matrix bridge…", Bridges.askingText("Matrix"))
    }

    @Test
    fun `errors from opening a chat`() {
        val nf = Bridges.openError(HfcpException(404, "bridge.not_found", "No Discord user 123."), "Discord")
        assertEquals("No Discord user 123.", nf.message)
        assertFalse(nf.retry)
        assertFalse(nf.settings)
        assertEquals("That user shares no server with the bot.", Bridges.openError(403, "bridge.not_allowed", "that user shares no server with the bot", "Discord").message)
        assertEquals(
            "You haven’t connected Discord. Add a Discord bridge in Settings › Bridges.",
            Bridges.openError(404, "bridge.none", "you have no bridge for discord: set one up in your account’s bridges first", "Discord").message,
        )
        assertEquals("Your Discord bridge didn’t answer. Is it running?", Bridges.openError(503, "bridge.offline", "your Discord bridge didn’t answer", "Discord").message)
        assertEquals("Couldn’t open the chat on Discord.", Bridges.openError(500, "http_500", "Server error 500", "Discord").message)
        assertEquals("", Bridges.sentence("  "))
        assertEquals("Done!", Bridges.sentence("done!"))
        val off = Bridges.openError(503, "bridge.offline", "", "Matrix")
        assertEquals("Your Matrix bridge didn’t answer. Is it running?", off.message)
        assertTrue(off.retry)
        assertTrue(Bridges.openError(502, "bridge.unreachable", null, "Matrix").retry)
        val none = Bridges.openError(404, "bridge.none", null, "WhatsApp")
        assertTrue(none.settings)
        assertFalse(none.retry)
        assertTrue(Bridges.openError(403, "bridge.pending", null, "WhatsApp").settings)
        assertEquals("Discord doesn’t allow your bridge to open that chat.", Bridges.openError(403, "bridge.not_allowed", null, "Discord").message)
        assertEquals("That isn’t something your Matrix bridge can open. Check the address.", Bridges.openError(400, "bad_request", null, "Matrix").message)
        assertEquals("Your account can’t reach other networks. Ask an admin.", Bridges.openError(403, "reach.denied", null, "Matrix").message)
        // The app's generic error text is no message.
        assertEquals("Your Matrix bridge found no such person or chat on Matrix.", Bridges.openError(404, "bridge.not_found", "The server answered with an error (404).", "Matrix").message)
        val timeout = Bridges.openError(HfcpNetworkException("Can't reach the server.", FakeTimeoutException()), "Matrix")
        assertEquals("Your Matrix bridge didn’t answer in time.", timeout.message)
        assertTrue(timeout.retry)
        val net = Bridges.openError(HfcpNetworkException("Can't reach the server."), "Matrix")
        assertEquals("Can’t reach the server.", net.message)
        assertTrue(net.retry)
        assertTrue(Bridges.OPEN_TIMEOUT_MS >= 25_000)
    }

    private class FakeTimeoutException : Exception("timed out")

    @Test
    fun `status and the lock a bridge's chats start with`() {
        assertEquals(BridgeStatus.Active, Bridges.status(bridge("matrix")))
        assertEquals(BridgeStatus.Approval, Bridges.status(bridge("discord", approval = true, disabled = true)))
        assertEquals(BridgeStatus.Disabled, Bridges.status(bridge("discord", disabled = true)))
        assertEquals("Waiting for admin approval", BridgeStatus.Approval.label)
        assertEquals("Paused", BridgeStatus.Disabled.label)

        val discord = listOf(ReachedHost("discord.com", "platforms", "refuse", "compromised"), ReachedHost("gateway.discord.gg", "platforms", "refuse", "compromised"))
        assertEquals(ConvLevel.Compromised, Bridges.level(false, discord))
        val matrixOrg = listOf(ReachedHost("matrix.org", "platforms-e2ee", "refuse", "middleman"))
        assertEquals(ConvLevel.Compromised, Bridges.level(true, matrixOrg), "federated: red until a chat says it is encrypted")
        assertEquals(ConvLevel.Middleman, Bridges.level(false, matrixOrg))
        assertEquals(ConvLevel.Platform, Bridges.level(true, listOf(ReachedHost("matrix.alice.home"))))
        assertEquals(ConvLevel.Platform, Bridges.level(true, emptyList()))
        assertEquals(ConvLevel.Middleman, Bridges.level(false, listOf(ReachedHost("bridge.tail1.ts.net", "relay", "warn", "middleman"))))
        assertEquals(ConvLevel.Middleman, Bridges.level(false, emptyList(), serverLevel = "middleman"))
        assertEquals(discord, Bridges.refusedHosts(discord + ReachedHost("matrix.alice.home")))
    }

    @Test
    fun `presets, hosts and the run command`() {
        val discord = Bridges.presetOf("discord")!!
        assertEquals(listOf("discord.com", "gateway.discord.gg", "cdn.discordapp.com", "media.discordapp.net"), discord.reaches)
        assertFalse(discord.federated)
        assertTrue(Bridges.presetOf("Matrix")!!.federated)
        assertTrue(Bridges.presetOf("matrix")!!.askHomeserver)
        assertNull(Bridges.presetOf("loop"))
        assertEquals(listOf("discord.com", "gateway.discord.gg"), Bridges.hostsOf(" Discord.com,gateway.discord.gg\ndiscord.com "))
        assertEquals("matrix.example.org", Bridges.homeserverHost("https://Matrix.example.org:8448/_matrix"))
        assertEquals("matrix.alice.home", Bridges.homeserverHost("matrix.alice.home"))
        assertEquals("", Bridges.homeserverHost("  "))
        assertTrue(Bridges.NET_RE.matches("my-net2"))
        assertFalse(Bridges.NET_RE.matches("My net"))
        val cmd = Bridges.runCommand("discord", "https://chat.alice.home/v1", "hfcp_bridge_x")
        assertTrue("HOMEWREN_BRIDGE_TOKEN=hfcp_bridge_x" in cmd && "./homewren-discord" in cmd)
        assertEquals("HOMEWREN_BRIDGE_TOKEN=hfcp_bridge_x DISCORD_BOT_TOKEN=… ./homewren-discord -config discord-bridge.json", cmd)
        assertEquals("In discord-bridge.json, set \"hfcp_url\": \"https://chat.alice.home/v1\".", Bridges.configNote("discord", "https://chat.alice.home/v1"))
        assertEquals("", Bridges.configNote("matrix", "https://chat.alice.home/v1"))
        assertTrue("HCPM_HCP_TOKEN=hfcp_bridge_x" in Bridges.runCommand("matrix", "https://chat.alice.home/v1", "hfcp_bridge_x"))
        assertTrue("HOMEWREN_URL=https://chat.alice.home/v1" in Bridges.runCommand("loop", "https://chat.alice.home/v1", "t"))
        val made = Hfcp.json.decodeFromString(NewBridge.serializer(), """{"bridge":{"id":"b_1","net":"discord","name":"Discord","owner":"alice","user":"*discord/alice",
            "federated":false,"reaches":[{"host":"discord.com","category":"platforms","action":"refuse","level":"compromised"}],"features":["edit"],
            "relays_household":false,"disabled":false,"allow_refused":false,"needs_approval":true,"created_at":"2026-12-15T10:00:00Z","transport":"http"},"token":"hfcp_bridge_x"}""")
        assertEquals("hfcp_bridge_x", made.credential)
        assertTrue(made.bridge.needsApproval)
        assertEquals(BridgeStatus.Approval, Bridges.status(made.bridge))
        assertEquals("s3cret", Hfcp.json.decodeFromString(NewBridge.serializer(), """{"bridge":{"id":"b_2","net":"telegram"},"secret":"s3cret"}""").credential)
    }

    private fun conv(owner: String, bridges: String, type: String = "group") = Hfcp.json.decodeFromString(
        Conversation.serializer(),
        """{"id":"c_p","type":"$type","bridges":$bridges,"members":[{"addr":"$owner","role":"owner"},{"addr":"bob","role":"member"},
            {"addr":"discord/1","kind":"bridged","bridged":{"net":"discord","remote":"dave"}}]}""",
    )

    @Test
    fun `only the owner adds household members to a portal that relays them`() {
        val same = { a: String, b: String -> a.equals(b, ignoreCase = true) }
        val portal = """[{"id":"b_discord","net":"discord","name":"Discord"}]"""
        assertEquals(PortalAdd.Ok, Bridges.portalAdd(conv("alice", portal), "alice", listOf(bridge("discord", relays = true)), same))
        assertEquals(PortalAdd.NoRelay, Bridges.portalAdd(conv("alice", portal), "alice", listOf(bridge("discord")), same))
        assertEquals(PortalAdd.NoRelay, Bridges.portalAdd(conv("alice", portal), "alice", emptyList(), same))
        assertEquals(PortalAdd.NotOwner, Bridges.portalAdd(conv("bob", portal), "alice", listOf(bridge("discord", relays = true)), same))
        assertEquals(PortalAdd.NotOwner, Bridges.portalAdd(conv("alice", portal, type = "direct"), "alice", listOf(bridge("discord", relays = true)), same))
        assertEquals(PortalAdd.NotPortal, Bridges.portalAdd(conv("bob", "[]"), "alice", emptyList(), same))
        assertEquals(
            "Their messages will go to Discord through your bridge, labelled with their name.",
            Bridges.relayWarning("Discord"),
        )
    }

    /** Alice's server bridges Matrix; her group has Bob, who is on Matrix, and Charlie, whose own server is ours here. */
    @Test
    fun `someone else's bridged contact in a shared chat has a name and a network, and can't be reached directly`() {
        val bob = "matrix/bob:matrix.org@home.example"
        val c = Hfcp.json.decodeFromString(
            Conversation.serializer(),
            """{"id":"c_s","type":"group","host":"home.example","federation":"on","tier":"external","members":[
                {"addr":"alice@home.example","display_name":"Alice","role":"owner","network":"hfcp","trust":"paired"},
                {"addr":"$bob","display_name":"Bob","network":"matrix","trust":"paired"},
                {"addr":"loop/dave@home.example","display_name":"","network":"loop"},
                {"addr":"charlie@other.example","display_name":"Charlie"}]}""",
        )
        val store = ChatStore { 0L }
        store.setIdentity(User(addr = "charlie", displayName = "Charlie"), "d_1", Discovery("0.1", domain = "other.example"))
        val e = store.mergeConv(c)!!
        val (_, member, unnamed, me) = e.info.members

        assertEquals("Bob", store.memberName(member))
        assertEquals("Bob", store.nameIn(e, bob))
        assertEquals("matrix", e.info.memberNetwork(member))
        assertEquals("Matrix", Networks.label(e.info.memberNetwork(member)))
        assertEquals("matrix.org", e.info.networks().single { it.net == "matrix" }.servers.single())
        assertNull(store.presenceOf(member.addr, member.kind, member.network))
        // A network this app has never heard of, and no name.
        assertEquals("dave", store.memberName(unnamed))
        assertEquals("Loop", Networks.label(e.info.memberNetwork(unnamed)))
        assertTrue(store.isMe(me.addr))

        // The address keeps the other server's domain, and isn't our own Matrix contact of the same name.
        assertEquals(bob, Bridges.addrLine(bob, "other.example"))
        assertTrue(store.same(bob, bob.uppercase()))
        assertFalse(store.same(bob, "matrix/bob:matrix.org"))
        assertEquals("bob:matrix.org", Addresses.localpart(bob))
        assertEquals("matrix%2Fbob%3Amatrix.org%40home.example", Bridges.addrSegment(bob))

        // Never offered as someone to message, call or add: not in people lists, not looked up as a remote address.
        assertFalse(Bridges.inPeopleLists(bob, "person"))
        assertFalse(Reaching.looksRemote(bob, "other.example"))
        assertEquals(emptyList(), store.bridgedPeople("matrix"))
    }
}
