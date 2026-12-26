package com.amolven.hcp.core

import com.amolven.hcp.core.api.Body
import com.amolven.hcp.core.api.Conversation
import com.amolven.hcp.core.api.Event
import com.amolven.hcp.core.api.Feature
import com.amolven.hcp.core.api.From
import com.amolven.hcp.core.api.Hcp
import com.amolven.hcp.core.api.Message
import com.amolven.hcp.core.api.Networks
import com.amolven.hcp.core.api.SyncSnapshot
import com.amolven.hcp.core.api.Ts
import com.amolven.hcp.core.api.external
import com.amolven.hcp.core.api.has
import com.amolven.hcp.core.api.memberNetwork
import com.amolven.hcp.core.api.missing
import com.amolven.hcp.core.api.networks
import com.amolven.hcp.core.api.originNet
import com.amolven.hcp.core.state.Timeline
import com.amolven.hcp.core.state.networks
import kotlinx.datetime.TimeZone
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Conversation tiers and features (spec §6.2): parsing with defaults, `has`, and naming the other network. */
class FeaturesTest {
    private fun conv(json: String): Conversation = Hcp.json.decodeFromString(Conversation.serializer(), json)

    @Test
    fun `an older server's conversation is an HCP chat with every feature of its time`() {
        val c = conv("""{"id":"c_1","type":"direct","members":[{"addr":"asha","display_name":"Asha","role":"owner","read_n":3}]}""")
        assertNull(c.tier)
        assertNull(c.features)
        assertFalse(c.external)
        Feature.entries.forEach { assertEquals(!it.listed, c.has(it), it.wire) }
        assertEquals(emptyList(), c.missing())
        assertEquals("person", c.members[0].kind)
        assertNull(c.members[0].network)
        assertEquals(emptyList(), c.bridges)
        assertEquals(emptyList(), c.networks())
    }

    @Test
    fun `features gate exactly what is listed, and unknown names and fields are ignored`() {
        val c = conv(
            """{"id":"c_2","type":"direct","tier":"external","features":["edit","replies","files","polls","teleport"],"future_field":{"x":1},
               "members":[{"addr":"maya@home.example","display_name":"Maya"},{"addr":"sam@jabber.org","display_name":"Sam","network":"xmpp","kind":"person"}]}""",
        )
        assertTrue(c.external)
        assertTrue(c.has(Feature.Edit))
        assertTrue(c.has(Feature.Replies))
        assertTrue(c.has(Feature.Files))
        assertTrue(c.has(Feature.Polls))
        assertFalse(c.has(Feature.Reactions))
        assertFalse(c.has(Feature.Calls))
        assertEquals(
            listOf(Feature.Reactions, Feature.Delete, Feature.Read, Feature.Pins, Feature.Ephemeral, Feature.Calls, Feature.Lists, Feature.SharedHistory, Feature.Later, Feature.Bots),
            c.missing(),
        )
        // An empty list means nothing beyond plain messages; a null tier or an unknown one means hcp.
        assertEquals(Feature.entries.size, conv("""{"id":"c_3","features":[]}""").missing().size)
        assertFalse(conv("""{"id":"c_4","tier":null,"features":null}""").external)
        assertFalse(conv("""{"id":"c_5","tier":"something-new"}""").external)
        assertTrue(conv("""{"id":"c_6","features":null}""").has(Feature.Calls))
    }

    @Test
    fun `networks come from members, then bridges, then origins, then another network`() {
        val xmpp = conv(
            """{"id":"c_x","tier":"external","members":[{"addr":"asha"},{"addr":"sam@jabber.org","network":"xmpp"},{"addr":"kai@chat.example","network":"hcp"}]}""",
        )
        assertNull(xmpp.memberNetwork(xmpp.members[0]))
        assertEquals("xmpp", xmpp.memberNetwork(xmpp.members[1]))
        assertNull(xmpp.memberNetwork(xmpp.members[2]), "a remote HCP member is on HCP")
        assertEquals("XMPP · jabber.org", Networks.summary(xmpp.networks()))

        val wa = conv(
            """{"id":"c_w","tier":"external","bridges":[{"id":"b_wa","net":"whatsapp","name":"WhatsApp","federated":false,"reaches":["web.whatsapp.com"]}],
               "members":[{"addr":"asha"},{"addr":"whatsapp/+919800000000","kind":"bridged"}]}""",
        )
        assertEquals("whatsapp", wa.memberNetwork(wa.members[1]))
        assertEquals("WhatsApp", Networks.summary(wa.networks()))

        val mx = conv(
            """{"id":"c_m","tier":"external","bridges":[{"net":"matrix","federated":true,"servers":["matrix.org","sam.example"]}],
               "members":[{"addr":"matrix/sam:matrix.org","kind":"bridged","bridged":{"net":"matrix","remote":"@sam:matrix.org"}}]}""",
        )
        assertEquals("Matrix · matrix.org +1", Networks.summary(mx.networks()))
        // Without `remote`, the server comes from the address (`matrix/id:server`).
        val mx2 = conv(
            """{"id":"c_m2","tier":"external","bridges":[{"net":"matrix","federated":true}],
               "members":[{"addr":"matrix/bob:example.org","kind":"bridged","bridged":{"net":"matrix"}}]}""",
        )
        assertEquals("Matrix · example.org", Networks.summary(mx2.networks()))

        val both = conv("""{"id":"c_b","tier":"external","bridges":[{"net":"whatsapp"}],"members":[{"addr":"sam@jabber.org","network":"xmpp"}]}""")
        assertEquals("WhatsApp, XMPP", Networks.summary(both.networks()))

        val bare = conv("""{"id":"c_n","tier":"external","members":[{"addr":"asha"}]}""")
        assertEquals("XMPP", Networks.summary(bare.networks(listOf(null, "xmpp"))))
        assertEquals("Another network", Networks.summary(bare.networks()))

        // An HCP chat names no networks, whatever its members carry.
        assertEquals(emptyList(), conv("""{"id":"c_h","members":[{"addr":"sam@jabber.org","network":"xmpp"}]}""").networks())
    }

    @Test
    fun `labels and origins`() {
        assertEquals("XMPP", Networks.label("xmpp"))
        assertEquals("WhatsApp", Networks.label("WhatsApp"))
        assertEquals("Loopback test", Networks.label("loopback", "Loopback test"))
        assertEquals("Zulip", Networks.label("zulip"))
        assertEquals("Another network", Networks.label(null))
        val m = Message(id = "m", from = From("x"), origin = buildJsonObject { put("net", "whatsapp"); put("remote_id", "1") })
        assertEquals("whatsapp", m.originNet())
        assertNull(Message(id = "n", from = From("x")).originNet())
    }

    @Test
    fun `a conversation's fields survive the store and its cache, and read receipts follow the feature`() {
        val r = Recorded.load()
        val (store, _) = recordedStore(r)
        val e = store.entry(r.direct)!!
        // Bob read our message: "Seen" while read receipts work…
        store.upsertMessage(Message(id = "a", conv = r.direct, n = 2, from = From(r.asha), ts = Ts(recv = "2026-12-14T19:11:30Z"), body = Body("hi")))
        store.applyEvents(listOf(Event(seq = store.lastSeq + 1, type = "read.updated", conv = r.direct, data = buildJsonObject { put("addr", r.bob); put("n", 2) })))
        fun seen() = Timeline.rows(store, e, TimeZone.UTC).filterIsInstance<Timeline.MessageRow>().any { it.seen.isNotEmpty() }
        assertTrue(seen())
        // …and none once the conversation reaches someone who doesn't send them.
        store.mergeConv(e.info.copy(tier = "external", features = listOf("edit", "replies")))
        assertFalse(seen())
        assertTrue(e.info.external)
        // Nothing says which network: the members are local and no message came through a bridge.
        assertEquals("Another network", Networks.summary(e.networks()))
        // A conv.updated from an older server (no fields) reads as HCP with every feature again.
        store.mergeConv(e.info.copy(tier = null, features = null))
        assertTrue(seen())

        // The cache keeps them (encodeDefaults is off, so absent stays absent).
        store.mergeConv(e.info.copy(tier = "external", features = listOf("edit")))
        val snapshot = Hcp.json.decodeFromString(SyncSnapshot.serializer(), Hcp.json.encodeToString(SyncSnapshot.serializer(), SyncSnapshot(conversations = listOf(e.info))))
        assertEquals("external", snapshot.conversations[0].tier)
        assertEquals(listOf("edit"), snapshot.conversations[0].features)
        val older = Hcp.json.encodeToString(Conversation.serializer(), e.info.copy(tier = null, features = null))
        assertFalse("features" in older)
    }

    @Test
    fun missingCountsOnlyWhatYourServerOffers() {
        val c = conv("""{"id":"c_9","tier":"hcp","features":["edit","delete","reactions","replies","read","files","shared_history","ephemeral"]}""")
        // A server without calls or bots: a local chat lacks nothing.
        assertEquals(emptyList(), c.missing(listOf("edit", "delete", "reactions", "replies", "read", "files", "shared_history", "ephemeral", "search")))
        // Without discovery features (older server), everything the app knows counts.
        assertEquals(listOf(Feature.Pins, Feature.Polls, Feature.Calls, Feature.Lists, Feature.Later, Feature.Bots), c.missing())
    }
}
