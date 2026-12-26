package com.amolven.homewren.calls

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import com.amolven.homewren.session.Chat

/** Decline (on the incoming-call notification) and Hang up (on the ongoing one). Answer opens [CallActivity]. */
class CallActions : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val calls = Chat.get(context).callManager
        when (intent.action) {
            DECLINE -> calls.decline()
            HANG_UP -> calls.hangUp()
        }
    }

    companion object {
        const val DECLINE = "com.amolven.homewren.DECLINE_CALL"
        const val HANG_UP = "com.amolven.homewren.HANG_UP"

        fun intent(context: Context, action: String): Intent = Intent(context, CallActions::class.java).setAction(action)
    }
}
