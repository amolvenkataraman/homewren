package com.amolven.homewren.session

import java.math.BigInteger
import java.security.MessageDigest

/**
 * Ed25519 signature verification (RFC 8032 §5.1.7), for the server's signed TLS statement (spec §5.4). The platform
 * has Ed25519 only from Android 13 (API 33) and the app runs from API 29, so it carries this small verifier: the
 * RFC's reference algorithm on BigInteger. It only ever handles public data (a public key, a message, a signature),
 * so constant time doesn't matter; speed is a few milliseconds, once per connection.
 */
object Ed25519 {
    private val TWO: BigInteger = BigInteger.valueOf(2) // BigInteger.TWO is API 33+
    private val P: BigInteger = BigInteger.ONE.shiftLeft(255).subtract(BigInteger.valueOf(19))
    private val L: BigInteger = BigInteger.ONE.shiftLeft(252).add(BigInteger("27742317777372353535851937790883648493"))
    private val D: BigInteger = BigInteger.valueOf(-121665).multiply(inv(BigInteger.valueOf(121666))).mod(P)
    private val SQRT_M1: BigInteger = TWO.modPow(P.subtract(BigInteger.ONE).shiftRight(2), P)
    private val TWO_D = D.shiftLeft(1).mod(P)

    /** A point in extended coordinates (X, Y, Z, T), x = X/Z, y = Y/Z, xy = T/Z. */
    private class Pt(val x: BigInteger, val y: BigInteger, val z: BigInteger, val t: BigInteger)

    private val ZERO_PT = Pt(BigInteger.ZERO, BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO)
    private val G: Pt = run {
        val y = BigInteger.valueOf(4).multiply(inv(BigInteger.valueOf(5))).mod(P)
        val x = recoverX(y, 0)!!
        Pt(x, y, BigInteger.ONE, x.multiply(y).mod(P))
    }

    private fun inv(v: BigInteger): BigInteger = v.modPow(P.subtract(TWO), P)

    private fun add(a: Pt, b: Pt): Pt {
        val aa = a.y.subtract(a.x).multiply(b.y.subtract(b.x)).mod(P)
        val bb = a.y.add(a.x).multiply(b.y.add(b.x)).mod(P)
        val c = a.t.multiply(TWO_D).multiply(b.t).mod(P)
        val dd = a.z.shiftLeft(1).multiply(b.z).mod(P)
        val e = bb.subtract(aa)
        val f = dd.subtract(c)
        val g = dd.add(c)
        val h = bb.add(aa)
        return Pt(e.multiply(f).mod(P), g.multiply(h).mod(P), f.multiply(g).mod(P), e.multiply(h).mod(P))
    }

    private fun mul(s0: BigInteger, p0: Pt): Pt {
        var s = s0
        var p = p0
        var q = ZERO_PT
        while (s.signum() > 0) {
            if (s.testBit(0)) q = add(q, p)
            p = add(p, p)
            s = s.shiftRight(1)
        }
        return q
    }

    private fun same(a: Pt, b: Pt): Boolean =
        a.x.multiply(b.z).subtract(b.x.multiply(a.z)).mod(P).signum() == 0 &&
            a.y.multiply(b.z).subtract(b.y.multiply(a.z)).mod(P).signum() == 0

    private fun recoverX(y: BigInteger, sign: Int): BigInteger? {
        if (y >= P) return null
        val x2 = y.multiply(y).subtract(BigInteger.ONE).multiply(inv(D.multiply(y).multiply(y).add(BigInteger.ONE))).mod(P)
        if (x2.signum() == 0) return if (sign == 1) null else BigInteger.ZERO
        var x = x2.modPow(P.add(BigInteger.valueOf(3)).shiftRight(3), P)
        if (x.multiply(x).subtract(x2).mod(P).signum() != 0) x = x.multiply(SQRT_M1).mod(P)
        if (x.multiply(x).subtract(x2).mod(P).signum() != 0) return null
        if ((if (x.testBit(0)) 1 else 0) != sign) x = P.subtract(x)
        return x
    }

    private fun littleEndian(b: ByteArray): BigInteger = BigInteger(1, b.reversedArray())

    private fun decompress(b: ByteArray): Pt? {
        if (b.size != 32) return null
        var y = littleEndian(b)
        val sign = if (y.testBit(255)) 1 else 0
        y = y.clearBit(255)
        val x = recoverX(y, sign) ?: return null
        return Pt(x, y, BigInteger.ONE, x.multiply(y).mod(P))
    }

    /** Whether [sig] is [publicKey]'s signature over [message]. */
    fun verify(publicKey: ByteArray, message: ByteArray, sig: ByteArray): Boolean {
        if (publicKey.size != 32 || sig.size != 64) return false
        val a = decompress(publicKey) ?: return false
        val rBytes = sig.copyOfRange(0, 32)
        val r = decompress(rBytes) ?: return false
        val s = littleEndian(sig.copyOfRange(32, 64))
        if (s >= L) return false
        val h = littleEndian(MessageDigest.getInstance("SHA-512").run { update(rBytes); update(publicKey); digest(message) }).mod(L)
        return same(mul(s, G), add(r, mul(h, a)))
    }

    /**
     * What people compare (§4.1): the first 16 bytes of the key's SHA-256, in hex groups of four. Computed here from
     * the key itself, never taken from an answer. Null when [key] isn't an Ed25519 key.
     */
    fun fingerprint(key: String): String? {
        val raw = key.removePrefix("ed25519:").takeIf { it != key } ?: return null
        val pub = runCatching { java.util.Base64.getUrlDecoder().decode(raw) }.getOrNull()?.takeIf { it.size == 32 } ?: return null
        return MessageDigest.getInstance("SHA-256").digest(pub).take(16).joinToString("") { "%02x".format(it) }.chunked(4).joinToString(":")
    }

    /** [verify] for the wire forms: the key as `ed25519:<base64url>`, the signature as base64url (no padding). */
    fun verify(key: String, text: String, sig: String): Boolean {
        val raw = key.removePrefix("ed25519:").takeIf { it != key } ?: return false
        val dec = java.util.Base64.getUrlDecoder()
        return runCatching { verify(dec.decode(raw), text.toByteArray(), dec.decode(sig)) }.getOrDefault(false)
    }
}
