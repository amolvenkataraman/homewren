package com.amolven.hcp.notify

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.core.app.RemoteInput
import com.amolven.hcp.session.Chat
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.launch

/**
 * A message notification's Reply and Mark read. Reply sends with a fresh txn like any message (so a retry never
 * sends twice); the notification first shows the reply at once, then goes once the server has it.
 */
class NotificationActions : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val conv = intent.getStringExtra(EXTRA_CONV) ?: return
        val n = intent.getLongExtra(EXTRA_N, 0L)
        val chat = Chat.get(context)
        val pending = goAsync()
        MainScope().launch {
            try {
                when (intent.action) {
                    REPLY -> {
                        val text = RemoteInput.getResultsFromIntent(intent)?.getCharSequence(KEY_TEXT)?.toString()?.trim()
                        if (!text.isNullOrEmpty()) {
                            val me = chat.store.me
                            val thread = chat.tracker.thread(conv)
                            if (me != null && thread != null) chat.notifier.show(thread, me, replied = text)
                            chat.replyFromNotification(conv, text)
                        }
                    }
                    MARK_READ -> chat.markReadFromNotification(conv, n)
                }
            } finally {
                pending.finish()
            }
        }
    }

    companion object {
        const val REPLY = "com.amolven.hcp.REPLY"
        const val MARK_READ = "com.amolven.hcp.MARK_READ"
        const val KEY_TEXT = "text"
        private const val EXTRA_CONV = "conv"
        private const val EXTRA_N = "n"

        fun intent(context: Context, action: String, conv: String, n: Long): Intent =
            Intent(context, NotificationActions::class.java).setAction(action).putExtra(EXTRA_CONV, conv).putExtra(EXTRA_N, n)
    }
}
