package com.amolven.homewren.session

import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.net.AddressList
import com.amolven.homewren.core.net.LocalRoute
import com.amolven.homewren.core.net.Routes
import com.amolven.homewren.core.net.TlsPin
import kotlinx.serialization.Serializable

/**
 * What a signed-in device remembers: the server, its discovery document, the bearer token and device, and who signed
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
    val tlsPin: TlsPin? = null,
    /** The same server's local addresses (spec §4.1), as it last listed them; used only with [tlsPin]. */
    val routes: List<LocalRoute> = emptyList(),
    /** What the server's file URLs begin with, when that isn't [api]: a server at home without a public address. */
    val files: String? = null,
) {
    val host: String get() = origin.substringAfter("://")

    /**
     * This session with the addresses the server just listed. Signed in at a local address (no internet that day): its
     * public address becomes the session's, and the local one stays as one of its local addresses, whether or
     * not the server lists it. Another server's list changes nothing.
     */
    fun adopting(list: AddressList): SavedSession {
        if (tlsPin == null || list.key != tlsPin.key) return this
        val pub = list.public?.let(ServerAddress::parse)?.takeIf { !it.plainHttp }
        val api = list.api?.trimEnd('/')
        // Signed in at an address with the server's own certificate, which it proved with this key.
        val here = routes.firstOrNull { it.pinned && it.url == origin }
        val move = here != null && pub != null && api != null && ServerAddress.parse(api)?.origin == pub.origin
        val at = if (move) copy(origin = pub!!.origin, api = api!!) else this
        return at.copy(files = api?.takeIf { it != at.api }, routes = Routes.keep(list, tlsPin, at.origin, here ?: routes.firstOrNull { it.kept }))
    }
}
