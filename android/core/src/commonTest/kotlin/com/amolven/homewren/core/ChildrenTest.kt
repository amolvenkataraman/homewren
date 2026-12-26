// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core

import com.amolven.homewren.core.api.Approval
import com.amolven.homewren.core.api.Child
import com.amolven.homewren.core.api.ChildContact
import com.amolven.homewren.core.api.ChildLog
import com.amolven.homewren.core.api.ChildPerson
import com.amolven.homewren.core.api.ChildQuiet
import com.amolven.homewren.core.api.ChildRules
import com.amolven.homewren.core.api.Children
import com.amolven.homewren.core.api.Event
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Member
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Poll
import com.amolven.homewren.core.api.QuietSpan
import com.amolven.homewren.core.api.QuietTimes
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.Entry
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Children's accounts (spec §6.13): the words, what the screens leave out, and the store's part; pins (§6.14) too. */
class ChildrenTest {
    private val heidi = ChildContact("heidi", "Heidi")
    private val grace = ChildContact("grace", "Grace")
    private val dave = ChildContact("dave@d.example", "Dave", "hfcp")
    private fun child(rules: ChildRules = ChildRules(), quiet: ChildQuiet = ChildQuiet(QuietTimes("21:00", "07:00"), "UTC", now = true), people: List<ChildPerson> = emptyList()) =
        Child("grace", "Grace", rules = rules, quiet = quiet, guardians = listOf(heidi), people = people)
    private fun person(addr: String, name: String = "", always: Boolean = false, trusted: Boolean = false) =
        ChildPerson(addr, name, if ('@' in addr) "hfcp" else null, "approved", always, trusted)

    @Test
    fun `quiet hours stop a chat unless everyone in it is always reachable`() {
        val c = child(people = listOf(person("aunt@x.example", trusted = true), person("frank")))
        val home = Member("heidi@a.example")
        assertEquals(listOf("heidi", "aunt@x.example"), Children.alwaysReachable(c).map { it.addr })
        assertFalse(Children.quietStops(c, listOf(home)))
        assertFalse(Children.quietStops(c, listOf(Member("xmpp:aunt@x.example", network = "xmpp"))))
        assertTrue(Children.quietStops(c, listOf(home, Member("frank"))))
        assertFalse(Children.quietStops(c.copy(quiet = c.quiet.copy(now = false)), listOf(Member("frank"))))
        assertFalse(Children.quietStops(null, listOf(Member("frank"))))
    }

    @Test
    fun `calls and attachments - everyone, people close to the child, or nobody but guardians and trusted adults`() {
        val c = child(people = listOf(person("dave@d.example"), person("aunt@x.example", always = true), person("coach@x.example", trusted = true)))
        fun at(a: String, net: String = "hfcp") = Member(a, network = net)
        val home = listOf(Member("heidi@a.example"), Member("frank"))
        assertFalse(Children.stops(null, Children.OFF, listOf(at("dave@d.example"))))
        assertFalse(Children.stops(c, Children.EVERYONE, listOf(at("dave@d.example"))))
        assertTrue(Children.stops(c, Children.CLOSE, listOf(at("dave@d.example"))))
        assertFalse(Children.stops(c, Children.CLOSE, home + at("xmpp:aunt@x.example", "xmpp")))
        assertTrue(Children.stops(c, Children.OFF, home))
        assertTrue(Children.stops(c, Children.OFF, listOf(at("aunt@x.example"))))
        assertFalse(Children.stops(c, Children.OFF, listOf(home[0], at("coach@x.example"), Member("helper", kind = "bot"))))
        assertTrue("Calls are off, except with Heidi and coach@x.example." in Children.ruleLines(c.copy(rules = ChildRules(calls = Children.OFF))))
    }

    @Test
    fun `approvals say who asks and never what was written`() {
        fun ask(kind: String = "person", by: ChildContact? = null, title: String? = null, people: List<ChildContact> = listOf(dave)) =
            Children.approvalText(Approval(grace, kind, "c_1", title, people, by))
        assertEquals("Dave wants to chat with Grace", ask())
        assertEquals("Grace wants to chat with Dave", ask(by = grace))
        assertEquals("Frank wants to add Dave to a group with Grace", ask(by = ChildContact("frank", "Frank")))
        assertEquals("Grace was added to Chess with Dave", ask("group", title = "Chess"))
        assertEquals("Grace asks for Dave as a trusted adult", ask("trusted", by = grace))
        assertEquals("Grace was added to a group with a, b and 2 others", ask("group", people = listOf("a", "b", "c", "d").map { ChildContact(it) }))
    }

    @Test
    fun `the log in words`() {
        fun say(what: String, data: String = "{}") = Children.logText(ChildLog(by = heidi, what = what, data = Hfcp.json.parseToJsonElement(data).jsonObject), use24 = true)
        assertEquals("chose Friends of approved groups", say("stage", """{"stage":"groups"}"""))
        assertEquals("blocked dave@d.example", say("person", """{"addr":"xmpp:dave@d.example","name":"","state":"blocked"}"""))
        assertEquals("approved Frank, always reachable", say("person", """{"addr":"frank","name":"Frank","state":"approved","always":true}"""))
        assertEquals("said not now to someone", say("person", """{"state":"later"}"""))
        assertEquals("turned quiet hours off", say("quiet", """{"quiet":null}"""))
        assertEquals("set quiet hours: 21:00 to 07:00 · Friday and Saturday 22:00 to 08:00", say("quiet", """{"quiet":{"from":"21:00","to":"07:00","weekend":{"from":"22:00","to":"08:00"}}}"""))
        assertEquals("removed Judy as a trusted adult, and blocked them", say("untrusted", """{"name":"Judy","state":"blocked"}"""))
        assertEquals("changed the rules: paired servers allowed, calls off", say("rules", """{"calls":"off","paired":true}"""))
        assertEquals("set the guardians: Heidi and Bob", say("guardians", """{"names":["Heidi","Bob"]}"""))
        assertEquals("something_new", say("something_new"))
    }

    @Test
    fun `quiet hours in the household's zone, and as they are sent`() {
        assertEquals("08:00", Children.clock("2026-12-25T07:00:00Z", "Europe/Paris", use24 = true))
        assertTrue(Children.clock("2026-12-25T07:00:00Z", "Local", use24 = true).matches(Regex("""\d\d:\d\d""")))
        assertEquals("None", Children.quietText(null))
        assertEquals("9:00 PM to 7:00 AM", Children.quietText(QuietTimes("21:00", "07:00"), use24 = false).replace('\u202f', ' '))
        assertEquals("""{"from":"21:00","to":"07:00"}""", QuietTimes("21:00", "07:00").json().toString())
        assertEquals("""{"from":"21:00","to":"07:00","weekend":{"from":"22:00","to":"08:00"}}""", QuietTimes("21:00", "07:00", QuietSpan("22:00", "08:00")).json().toString())
        assertEquals("an admin", Children.list(emptyList()))
        assertEquals("Heidi, Frank or Judy", Children.list(listOf("Heidi", "Frank", "Judy")))
    }

    // ---------------------------------------------------------------- the store

    private fun event(store: ChatStore, type: String, conv: String? = null, data: JsonObject = JsonObject(emptyMap())) =
        (store.lastSeq + 1).let { store.applyEvents(listOf(Event(it, type, conv, data = data)), it) }

    @Test
    fun `events ask for the lists again, and only someone new is worth a notification`() {
        val (store, rec) = recordedStore(Recorded.load())
        rec.log.clear()
        event(store, "later.updated")
        event(store, "approval.new")
        event(store, "child.updated")
        assertEquals(listOf("later", "children new=true", "children new=false"), rec.log.filter { it.startsWith("later") || it.startsWith("children") })
        rec.log.clear()
        store.setChildren(emptyList(), listOf(Approval(grace)), null)
        assertEquals(emptyList(), rec.log)
        store.setChildren(emptyList(), listOf(Approval(grace)), null, new = true)
        assertEquals(listOf("approvals 1"), rec.log)
    }

    @Test
    fun `a child's rules decide what a chat offers`() {
        val r = Recorded.load()
        val (store, _) = recordedStore(r)
        val e: Entry = store.entry(r.direct)!!
        assertTrue(store.mayCall(e) && store.mayAttach(e) && !store.hushed(e))
        store.setChildren(emptyList(), emptyList(), child(rules = ChildRules(calls = Children.OFF), quiet = ChildQuiet()))
        assertTrue(!store.mayCall(e) && store.mayAttach(e) && !store.hushed(e))
        store.setChildren(emptyList(), emptyList(), child())
        assertTrue(!store.mayCall(e) && store.mayAttach(e) && store.hushed(e))
    }

    @Test
    fun `pins are kept, follow edits, and go with a deleted message`() {
        val r = Recorded.load()
        val (store, _) = recordedStore(r)
        val e = store.entry(r.direct)!!
        val old = Message(id = "m_old", conv = e.id, n = 0, from = com.amolven.homewren.core.api.From("bob"), type = Message.TYPE_POLL, poll = Poll("Dinner?"))
        val conv = Hfcp.json.encodeToJsonElement(com.amolven.homewren.core.api.Conversation.serializer(), e.info.copy(pins = listOf("m_old", "m_unseen"))).jsonObject
        event(store, "conv.updated", e.id, conv)
        assertEquals(listOf("m_old", "m_unseen"), e.info.pins)
        assertEquals(emptyList(), e.pinned)
        store.setPinned(e.id, listOf(old))
        assertEquals(listOf("m_old"), e.pinned.map { it.id })
        store.upsertMessage(old.copy(poll = Poll("Dinner?", closed = true)))
        assertEquals(true, e.pinned.single().poll?.closed)
        store.upsertMessage(old.copy(poll = null, deleted = true))
        assertEquals(emptyList(), e.pinned)
        assertEquals(listOf("m_unseen"), e.info.pins)
    }

    @Test
    fun `what a server sends is read, missing parts included`() {
        val c = Hfcp.json.decodeFromString(Child.serializer(), """{"addr":"grace","display_name":"Grace","stage":"family","rules":{"new_people":"nobody"},"quiet":{"hours":null,"time_zone":"UTC","now":false},"guardians":[{"addr":"heidi"}],"mine":true,"people":[],"groups":[{"conv":"c","title":null,"state":"asked"}],"waiting":1,"log":[{"at":"x","by":null,"what":"marked","data":{"stage":"family"}}]}""")
        assertNull(c.quiet.hours)
        assertEquals("heidi", c.guardians.single().name)
        assertEquals("made this a child's account: Family only", Children.logText(c.log.single()))
        assertEquals("turned quiet hours off", Children.logText(ChildLog(what = "quiet", data = JsonObject(mapOf("quiet" to JsonNull)))))
    }
}
