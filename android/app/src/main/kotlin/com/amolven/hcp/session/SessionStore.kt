package com.amolven.hcp.session

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import com.amolven.hcp.core.api.Discovery
import com.amolven.hcp.core.api.Hcp
import com.amolven.hcp.core.api.User
import kotlinx.serialization.Serializable
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * What a signed-in phone remembers: the server, its discovery document, the bearer token and device, and who signed
 * in. The password is never part of it.
 */
@Serializable
data class SavedSession(
    val origin: String,
    val api: String,
    val token: String,
    val deviceId: String,
    val username: String,
    val user: User,
    val discovery: Discovery,
    /**
     * The server's long-term key, pinned at sign-in (first use) for its signed TLS statement (spec §5.4). Null for
     * sessions saved before the app checked TLS: pinned on the next check.
     */
    val tlsPin: com.amolven.hcp.core.net.TlsPin? = null,
    /** The same server's local addresses (spec §4.1), as it last listed them; used only with [tlsPin]. */
    val routes: List<com.amolven.hcp.core.net.LocalRoute> = emptyList(),
) {
    val host: String get() = origin.substringAfter("://")
}

/**
 * Keeps the session on the phone, encrypted with an AES key that lives in the Android Keystore and never leaves it
 * (as Nilaya's account module does). Only platform APIs.
 */
class SessionStore(context: Context) {
    private val prefs = context.getSharedPreferences("session", Context.MODE_PRIVATE)

    fun load(): SavedSession? {
        val plain = prefs.getString(KEY, null)?.let(::open) ?: return null
        return runCatching { Hcp.json.decodeFromString(SavedSession.serializer(), plain) }.getOrNull()
    }

    fun save(session: SavedSession) {
        prefs.edit().putString(KEY, seal(Hcp.json.encodeToString(SavedSession.serializer(), session))).apply()
    }

    fun clear() {
        prefs.edit().remove(KEY).apply()
    }

    /** What the sign-in screen fills in after a sign-out on the server: not secret, kept in the clear. */
    var lastServer: String
        get() = prefs.getString(LAST_SERVER, "").orEmpty()
        set(value) = prefs.edit().putString(LAST_SERVER, value).apply()

    var lastUsername: String
        get() = prefs.getString(LAST_USER, "").orEmpty()
        set(value) = prefs.edit().putString(LAST_USER, value).apply()

    private fun key(): SecretKey {
        val store = KeyStore.getInstance(KEYSTORE).apply { load(null) }
        (store.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        val spec = KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build()
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE).apply { init(spec) }.generateKey()
    }

    /** AES-GCM; the stored value is the 12-byte nonce followed by the ciphertext. */
    private fun seal(plain: String): String {
        val cipher = Cipher.getInstance(TRANSFORM).apply { init(Cipher.ENCRYPT_MODE, key()) }
        return Base64.encodeToString(cipher.iv + cipher.doFinal(plain.toByteArray()), Base64.NO_WRAP)
    }

    /** Null if the value can't be read (the phone's keys were wiped): sign in again. */
    private fun open(sealed: String): String? = runCatching {
        val raw = Base64.decode(sealed, Base64.NO_WRAP)
        val cipher = Cipher.getInstance(TRANSFORM).apply { init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, raw, 0, NONCE)) }
        String(cipher.doFinal(raw, NONCE, raw.size - NONCE))
    }.getOrNull()

    private companion object {
        const val KEY = "session"
        const val LAST_SERVER = "last_server"
        const val LAST_USER = "last_username"
        const val ALIAS = "hcp-session"
        const val KEYSTORE = "AndroidKeyStore"
        const val TRANSFORM = "AES/GCM/NoPadding"
        const val NONCE = 12
    }
}
