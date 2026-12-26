package com.amolven.homewren.delivery

import android.content.Context
import com.amolven.homewren.session.Chat

/**
 * How messages reach the phone while the app is closed. Today: [ForegroundService], which keeps the WebSocket open
 * under a quiet "Connected" notification. No push goes through Google.
 *
 * The seam for UnifiedPush (later, not now): a second implementation registers with the person's distributor, sends
 * the endpoint to the server (`PUT /push/subscription`, §6.7) and, when a push arrives (ids only), calls
 * [Chat.onPushMessage]; the service then isn't needed. [Delivery.mode] picks one.
 */
interface BackgroundDelivery {
    /** Start delivering (signed in, and the person wants messages with the app closed). */
    fun start(context: Context)

    /** Stop (signed out, or turned off in the account screen). */
    fun stop(context: Context)
}

object ForegroundService : BackgroundDelivery {
    override fun start(context: Context) = ChatService.start(context)
    override fun stop(context: Context) = ChatService.stop(context)
}

object Delivery {
    /** The one mechanism in use. */
    var mode: BackgroundDelivery = ForegroundService

    /** Starts or stops background delivery to match the session and the setting. */
    fun update(context: Context) {
        val chat = Chat.get(context)
        if (chat.saved != null && chat.settings.backgroundDelivery) mode.start(context) else mode.stop(context)
    }
}
