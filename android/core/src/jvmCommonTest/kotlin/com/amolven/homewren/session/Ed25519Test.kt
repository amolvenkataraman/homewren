package com.amolven.homewren.session

import java.security.KeyPairGenerator
import java.security.Signature
import java.util.Base64
import kotlin.random.Random
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** The app's Ed25519 verifier (for the server's signed TLS statement, spec §5.4), against RFC 8032 and the JDK's. */
class Ed25519Test {
    private fun hex(s: String) = s.chunked(2).map { it.toInt(16).toByte() }.toByteArray()

    @Test
    fun rfc8032Vectors() {
        // RFC 8032 §7.1, TEST 1 (empty message) and TEST 2 (one byte).
        val pub1 = hex("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a")
        val sig1 = hex("e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b")
        assertTrue(Ed25519.verify(pub1, ByteArray(0), sig1))
        assertFalse(Ed25519.verify(pub1, byteArrayOf(0), sig1))
        val pub2 = hex("3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c")
        val sig2 = hex("92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00")
        assertTrue(Ed25519.verify(pub2, hex("72"), sig2))
        assertFalse("another key", Ed25519.verify(pub1, hex("72"), sig2))
    }

    @Test
    fun agreesWithTheJdk() {
        val kp = KeyPairGenerator.getInstance("Ed25519").generateKeyPair()
        val pub = kp.public.encoded.takeLast(32).toByteArray() // the SubjectPublicKeyInfo ends with the raw key
        repeat(20) { i ->
            val msg = Random(i).nextBytes(i * 7)
            val sig = Signature.getInstance("Ed25519").run { initSign(kp.private); update(msg); sign() }
            assertTrue(Ed25519.verify(pub, msg, sig))
            val bad = sig.copyOf().also { it[i % 64] = (it[i % 64].toInt() xor 1).toByte() }
            assertFalse(Ed25519.verify(pub, msg, bad))
            if (msg.isNotEmpty()) assertFalse(Ed25519.verify(pub, msg.copyOf().also { it[0] = (it[0].toInt() xor 1).toByte() }, sig))
        }
        // The wire forms used by GET /tls-binding.
        val text = "HFCP-TLS-v1\nchat.home.example\nserver\nB\n-\n1"
        val sig = Signature.getInstance("Ed25519").run { initSign(kp.private); update(text.toByteArray()); sign() }
        val enc = Base64.getUrlEncoder().withoutPadding()
        assertTrue(Ed25519.verify("ed25519:" + enc.encodeToString(pub), text, enc.encodeToString(sig)))
        assertFalse("the ed25519: prefix is required", Ed25519.verify(enc.encodeToString(pub), text, enc.encodeToString(sig)))
        assertFalse(Ed25519.verify("ed25519:" + enc.encodeToString(pub), text + "x", enc.encodeToString(sig)))
    }
}
