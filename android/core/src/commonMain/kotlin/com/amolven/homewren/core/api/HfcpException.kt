package com.amolven.homewren.core.api

import com.amolven.homewren.core.thisDevice
import kotlinx.io.IOException

/** An error answer from the server: HTTP status plus `{"error":{"code","message"}}` (§9). */
class HfcpException(val status: Int, val code: String, message: String) : Exception(message) {
    /** The token no longer works: signed out on the server (logout elsewhere, device revoked, account disabled). */
    val signedOut: Boolean get() = status == 401

    /** Worth retrying with the same request (sends are idempotent by txn). */
    val retryable: Boolean get() = status >= 500 || status == 429
}

/** The request never got an HTTP answer: offline, DNS, refused, timed out. */
class HfcpNetworkException(message: String, cause: Throwable? = null) : IOException(message, cause)

/**
 * The server's certificate isn't from an authority this phone trusts: a home server's own one, or something else
 * answering. Never "continue anyway": the person can check who it is (§4.1).
 */
class UntrustedCertificateException(host: String, cause: Throwable? = null) :
    IOException("$host uses its own certificate, which no authority vouches for.", cause)

/** A failure that is about not reaching the server, rather than the server saying no. */
val Throwable.isNetwork: Boolean get() = this is IOException && this !is com.amolven.homewren.core.net.ForeignHostException

/** Worth trying again with the same request. */
val Throwable.isRetryable: Boolean get() = isNetwork || (this is HfcpException && retryable)

/** What to tell a person about a failed call. Callers rethrow cancellation before asking. */
fun Throwable.userMessage(host: String): String = when (this) {
    is HfcpException -> when {
        signedOut -> "This $thisDevice was signed out on the server. Sign in again."
        code == "rate_limited" -> "Too many attempts. Wait a minute and try again."
        code == "limit.upload_size" -> "That file is larger than the server accepts."
        code == "transport.insecure" -> "The server refused an unencrypted connection. Use its https:// address."
        code == "transport.third_party" -> message?.takeIf { it.isNotBlank() }
            ?: "The server refused this connection because a third party is in the path (a CDN, cloud proxy or tunnel)."
        else -> message?.takeIf { it.isNotBlank() } ?: "The server answered with an error ($status)."
    }
    is com.amolven.homewren.core.net.ThirdPartyHostException -> "This app refuses third parties, so it didn't contact ${com.amolven.homewren.core.net.redact(url)} (${entry.category})."
    is com.amolven.homewren.core.net.ForeignHostException -> "This app only talks to your own server, so it refused to contact another one (${com.amolven.homewren.core.net.redact(url)})."
    is kotlinx.serialization.SerializationException -> "$host sent something this app doesn't understand. The app or the server may need updating."
    is UntrustedCertificateException -> message.orEmpty()
    is IOException -> "Couldn't reach $host. Check your connection."
    else -> message ?: "Something went wrong (${this::class.simpleName})."
}
