package com.amolven.homewren.core

import com.amolven.homewren.core.api.ConvParty
import com.amolven.homewren.core.api.Conversation
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.net.ConvLock
import com.amolven.homewren.core.net.LockState
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** A conversation's five-level lock (spec §5.4): parsing, the default without `security`, and precedence. */
class ConvLockTest {
    private fun conv(json: String): Conversation = Hfcp.json.decodeFromString(Conversation.serializer(), json)

    @Test
    fun `precedence is red over amber over yellow over green over dark green`() {
        assertEquals(listOf(ConvLevel.Local, ConvLevel.Secure, ConvLevel.Platform, ConvLevel.Middleman, ConvLevel.Compromised), ConvLevel.entries)
        assertEquals(ConvLevel.Secure, ConvLevel.worst(ConvLevel.Local, ConvLevel.Secure))
        assertEquals(ConvLevel.Platform, ConvLevel.worst(ConvLevel.Platform, ConvLevel.Secure))
        assertEquals(ConvLevel.Middleman, ConvLevel.worst(ConvLevel.Platform, ConvLevel.Middleman))
        assertEquals(ConvLevel.Compromised, ConvLevel.worst(ConvLevel.Compromised, ConvLevel.Middleman))
        for (a in ConvLevel.entries) for (b in ConvLevel.entries) assertEquals(ConvLevel.worst(a, b), ConvLevel.worst(b, a))
    }

    @Test
    fun `without security, local when federation is off and nobody is bridged, else secure`() {
        assertNull(conv("""{"id":"c"}""").security)
        assertEquals(ConvLevel.Local, ConvLock.level(conv("""{"id":"c","federation":"off"}""")))
        assertEquals(ConvLevel.Secure, ConvLock.level(conv("""{"id":"c","federation":"on"}""")))
        assertEquals(ConvLevel.Secure, ConvLock.level(conv("""{"id":"c","federation":"locked"}""")))
        assertEquals(ConvLevel.Secure, ConvLock.level(conv("""{"id":"c","federation":"off","members":[{"addr":"wa.1","kind":"bridged"}]}""")))
        assertEquals(ConvLevel.Secure, ConvLock.level(conv("""{"id":"c","federation":"off","bridges":[{"net":"whatsapp"}]}""")))
    }

    @Test
    fun `the server's level wins, and an unknown one reads as another network`() {
        val x = conv(
            """{"id":"c","federation":"on","security":{"level":"platform","parties":[{"kind":"xmpp","name":"jabber.org","host":"jabber.org","level":"platform","why":"Sam's server","extra":1}]}}""",
        )
        assertEquals(ConvLevel.Platform, ConvLock.level(x))
        assertEquals("jabber.org", x.security!!.parties.single().host)
        assertEquals(ConvLevel.Local, ConvLock.level(conv("""{"id":"c","federation":"on","security":{"level":"local"}}""")))
        assertEquals(ConvLevel.Platform, ConvLock.level(conv("""{"id":"c","federation":"off","security":{"level":"quantum"}}""")))
        // A security object without a level falls back to the default.
        assertEquals(ConvLevel.Local, ConvLock.level(conv("""{"id":"c","federation":"off","security":{"parties":[]}}""")))
    }

    @Test
    fun `the header shows the worst of the conversation and the account`() {
        val local = conv("""{"id":"c","federation":"off"}""")
        val xmpp = conv("""{"id":"c","security":{"level":"platform"}}""")
        // A green account adds nothing: a local chat stays dark green.
        assertEquals(ConvLevel.Local, ConvLock.effective(local, LockState.Secure))
        assertEquals(ConvLevel.Platform, ConvLock.effective(xmpp, LockState.Secure))
        assertFalse(ConvLock.fromAccount(xmpp, LockState.Secure))
        // Amber and red always show, in the account's words.
        assertEquals(ConvLevel.Middleman, ConvLock.effective(local, LockState.ThirdParty))
        assertEquals(ConvLevel.Middleman, ConvLock.effective(xmpp, LockState.ThirdParty))
        assertTrue(ConvLock.fromAccount(xmpp, LockState.ThirdParty))
        assertEquals(ConvLevel.Compromised, ConvLock.effective(xmpp, LockState.NotSecure))
        val red = conv("""{"id":"c","security":{"level":"compromised"}}""")
        assertEquals(ConvLevel.Compromised, ConvLock.effective(red, LockState.ThirdParty))
        assertFalse(ConvLock.fromAccount(red, LockState.ThirdParty))
        // Signed out: the conversation alone.
        assertEquals(ConvLevel.Platform, ConvLock.effective(xmpp, null))
    }

    @Test
    fun `unpaired HFCP servers are an unverified server`() {
        assertEquals("Unverified server", ConvLock.label(ConvLevel.Platform, listOf(ConvParty(kind = "hfcp", name = "chat.example", level = "platform"))))
        assertEquals("Another network", ConvLock.label(ConvLevel.Platform, listOf(ConvParty(kind = "xmpp", name = "jabber.org", level = "platform"))))
        assertEquals("Another network", ConvLock.label(ConvLevel.Platform, emptyList()))
        assertEquals("Local only", ConvLock.label(ConvLevel.Local, emptyList()))
    }
}
