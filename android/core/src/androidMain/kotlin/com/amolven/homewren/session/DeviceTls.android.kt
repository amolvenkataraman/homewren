package com.amolven.homewren.session

import android.net.ssl.SSLSockets
import android.os.Build
import android.util.Log
import okhttp3.OkHttpClient
import java.security.KeyStore
import java.security.cert.X509Certificate
import javax.net.ssl.SSLSocket

/** Android's own store: `system:` CAs came with the phone, `user:` ones were installed under Settings › Security. */
internal actual fun deviceCas(): DeviceCas {
    val store = KeyStore.getInstance("AndroidCAStore").apply { load(null) }
    fun under(prefix: String) = store.aliases().toList().filter { it.startsWith(prefix) }.mapNotNull { store.getCertificate(it) as? X509Certificate }
    return DeviceCas(shipped = under("system:"), installed = under("user:"))
}

/**
 * SSLSockets.exportKeyingMaterial is Android 12 (API 31) and later, for the platform's own TLS sockets only. On
 * Android 10 and 11 the check stays unchecked; the headers the network sent are dropped, so nobody can fill it in.
 */
internal actual fun exportKeyingMaterial(socket: SSLSocket, label: String, context: ByteArray, size: Int): ByteArray? {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.S || !SSLSockets.isSupportedSocket(socket)) return null
    return SSLSockets.exportKeyingMaterial(socket, label, context, size)
}

/** The platform's trust manager already follows the app's network_security_config.xml. */
internal actual fun OkHttpClient.Builder.withDeviceTrust(): OkHttpClient.Builder = this

internal actual fun note(tag: String, message: String) {
    runCatching { Log.i(tag, message) } // not there in unit tests
}
