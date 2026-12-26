package com.amolven.homewren.core

import com.amolven.homewren.core.api.ContactRules
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.LookupOption
import com.amolven.homewren.core.api.LookupResult
import com.amolven.homewren.core.api.Member
import com.amolven.homewren.core.api.PickState
import com.amolven.homewren.core.api.Reaches
import com.amolven.homewren.core.api.Reaching
import com.amolven.homewren.core.api.RequestFrom
import com.amolven.homewren.core.api.RequestInfo
import com.amolven.homewren.core.api.RequestPreview
import com.amolven.homewren.core.api.Strangers
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.api.BridgedInfo
import com.amolven.homewren.core.state.Addresses
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Reach, contact rules, requests and the protocol picker (spec §6.10; web: test/reach.test.ts). */
class ReachTest {
    private fun opt(network: String, available: Boolean, trust: String = "open", preferred: Boolean = false, code: String? = null) =
        LookupOption(network, (if (network == "xmpp") "xmpp:" else "") + "dave@d.example", trust, "platform", available, preferred, code = code)

    @Test
    fun `addresses without the scheme, and their networks`() {
        assertEquals("bob@x.example", Reaching.displayAddr("xmpp:bob@x.example"))
        assertEquals("bob@x.example", Reaching.displayAddr("hfcp:bob@x.example"))
        assertEquals("alice", Reaching.displayAddr("alice"))
        assertEquals("xmpp", Reaching.networkOf("xmpp:bob@x.example"))
        assertEquals("hfcp", Reaching.networkOf("bob@x.example"))
        assertEquals("local", Reaching.networkOf("alice"))
        assertEquals("discord", Reaching.networkOf("discord/1", Member("discord/1", bridged = BridgedInfo(net = "Discord"))))
        assertEquals("bob", Addresses.localpart("xmpp:bob@x.example"))
        assertEquals("xmpp:bob@x.example", Reaching.addrFor("bob@x.example", "xmpp"))
        assertEquals("bob@x.example", Reaching.addrFor("xmpp:bob@x.example", "hfcp"))
    }

    @Test
    fun `an address elsewhere is worth a lookup, a name or our own domain isn't`() {
        assertTrue(Reaching.looksRemote("dave@d.example", "home.example"))
        assertTrue(Reaching.looksRemote(" Dave@D.Example ", null))
        assertTrue(Reaching.looksRemote("xmpp:dave@d.example", "home.example"))
        assertFalse(Reaching.looksRemote("carol@home.example", "home.example"))
        assertFalse(Reaching.looksRemote("dave", "home.example"))
        assertFalse(Reaching.looksRemote("dave@localhost", "home.example"))
    }

    @Test
    fun `the preselected option and the picker's state`() {
        assertEquals("hfcp", Reaching.defaultOption(listOf(opt("hfcp", true, preferred = true), opt("xmpp", true)))?.network)
        assertEquals("xmpp", Reaching.defaultOption(listOf(opt("hfcp", false), opt("xmpp", true)))?.network)
        assertNull(Reaching.defaultOption(listOf(opt("hfcp", false))))
        fun r(vararg o: LookupOption) = LookupResult("dave@d.example", o.toList())
        assertEquals(PickState.Lookup, Reaching.pickState(null, loading = true))
        assertEquals(PickState.Error, Reaching.pickState(null, loading = false, failed = true))
        assertEquals(PickState.Choose, Reaching.pickState(r(opt("hfcp", true), opt("xmpp", true)), false))
        assertEquals(PickState.Paired, Reaching.pickState(r(opt("hfcp", true, "paired"), opt("xmpp", false, code = "paired")), false))
        assertEquals(PickState.Single, Reaching.pickState(r(opt("hfcp", false, code = "not_hfcp"), opt("xmpp", true)), false))
        assertEquals(PickState.None, Reaching.pickState(r(opt("hfcp", false, code = "reach.denied")), false))
        assertEquals(PickState.Error, Reaching.pickState(r(opt("hfcp", false, code = "federation.unavailable"), opt("xmpp", false, code = "xmpp.off")), false))
    }

    @Test
    fun `reach and stranger choices`() {
        assertTrue(Reaches.lowers("open", "verified"))
        assertTrue(Reaches.lowers(null, "local"))
        assertTrue(Reaches.lowers("open", "servers"))
        assertFalse(Reaches.lowers("verified", "servers"))
        assertFalse(Reaches.lowers("local", "open"))
        assertEquals(listOf("requests", "refuse"), Strangers.choices("xmpp"))
        assertEquals(listOf("allow", "refuse"), Strangers.choices("discord"))
    }

    @Test
    fun `server answers decode`() {
        val lookup = Hfcp.json.decodeFromString(LookupResult.serializer(), """{"addr":"dave@d.example","options":[
            {"network":"hfcp","addr":"dave@d.example","trust":"open","level":"platform","available":true,"preferred":true,"display_name":"Dave","why":"An HFCP server that isn't paired with yours."},
            {"network":"xmpp","addr":"xmpp:dave@d.example","trust":"open","level":"platform","available":false,"code":"reach.denied","future":1}]}""")
        assertEquals("Dave", lookup.options[0].displayName)
        assertEquals("reach.denied", lookup.options[1].code)
        val rules = Hfcp.json.decodeFromString(ContactRules.serializer(), """{"reach":"verified","networks":[
            {"network":"hfcp","label":"HFCP","strangers":"requests","contacts":true,"paired":true,"reachable":true},
            {"network":"xmpp","label":"XMPP","strangers":"refuse","contacts":false,"reachable":false}],
            "allow":[{"network":"hfcp","match":"d.example","created_at":"2026-12-14T00:00:00Z"}]}""")
        assertEquals("verified", rules.reach)
        assertEquals(true, rules.networks[0].paired)
        assertNull(rules.networks[1].paired)
        assertFalse(rules.networks[1].reachable)
        assertEquals("d.example", rules.allow.single().match)
        val reqs = Hfcp.json.decodeFromString(ListSerializer(RequestInfo.serializer()), """[{"conv":{"id":"c_1","type":"direct","members":[]},
            "from":{"addr":"xmpp:dave@d.example","display_name":"","network":"xmpp","trust":"open"},"at":"2026-12-14T00:00:00Z","count":2,
            "preview":[{"id":"m_1","n":1,"from":"xmpp:dave@d.example","text":"hi\n there","at":"2026-12-14T00:00:00Z"}]}]""")
        assertEquals("dave@d.example: hi there", Reaching.requestLine(reqs.single()))
        assertEquals("open", Hfcp.json.decodeFromString(User.serializer(), """{"addr":"alice","reach":"open"}""").reach)
        assertEquals("paired", Hfcp.json.decodeFromString(Member.serializer(), """{"addr":"bob@b.example","network":"hfcp","trust":"paired"}""").trust)
    }

    @Test
    fun `request events update the pending requests, and an accepted one's conversation arrives`() {
        val r = Recorded.load()
        val (store, rec) = recordedStore(r)
        val conv = Conversation("c_req", type = "direct", members = listOf(Member(r.asha), Member("xmpp:dave@d.example", network = "xmpp")))
        store.setRequests(listOf(RequestInfo(conv, RequestFrom("xmpp:dave@d.example"), count = 1, preview = listOf(RequestPreview(text = "hi")))))
        assertEquals(1, store.requests.size)
        assertNull(store.entry("c_req"))
        store.applyEvents(listOf(Event(seq = store.lastSeq + 1, type = "request.new", conv = null, data = buildJsonObject {
            put("conv", "c_other"); put("from", "xmpp:erin@d.example")
        })))
        assertTrue("requests" in rec.log)
        rec.log.clear()
        val accepted = Hfcp.json.encodeToJsonElement(Conversation.serializer(), conv)
        store.applyEvents(listOf(
            Event(seq = store.lastSeq + 1, type = "request.removed", conv = null, data = buildJsonObject { put("conv", "c_req"); put("accepted", true) }),
            Event(seq = store.lastSeq + 2, type = "conv.created", conv = "c_req", data = accepted),
        ))
        assertTrue(store.requests.isEmpty())
        assertTrue("requests" in rec.log)
        assertNotNull(store.entry("c_req"))
        assertEquals("dave", store.personName("xmpp:dave@d.example"))
        store.reset()
        assertTrue(store.requests.isEmpty())
    }
}
