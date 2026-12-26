package com.amolven.homewren.notify

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.core.app.RemoteInput
import com.amolven.homewren.session.Chat
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.launch

/**
 * A message notification's Reply and Mark read, and "Not sent: tap to retry". Reply sends with a fresh txn like any
 * message (so a retry never sends twice) and keeps it in the outbox; the notification first shows the reply at once,
 * then goes once the server has it, or says "Not sent: tap to retry". Retry sends again with the same txn.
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
                    RETRY -> {
                        val txn = intent.getStringExtra(EXTRA_TXN)
                        val text = intent.getStringExtra(EXTRA_TEXT)
                        if (txn != null && text != null) chat.replyFromNotification(conv, text, txn)
                    }
                    MARK_READ -> chat.markReadFromNotification(conv, n)
                }
            } finally {
                pending.finish()
            }
        }
    }

    companion object {
        const val REPLY = "com.amolven.homewren.REPLY"
        const val MARK_READ = "com.amolven.homewren.MARK_READ"
        const val RETRY = "com.amolven.homewren.RETRY"
        private const val EXTRA_TXN = "txn"
        private const val EXTRA_TEXT = "reply_text"
        const val KEY_TEXT = "text"
        private const val EXTRA_CONV = "conv"
        private const val EXTRA_N = "n"

        fun intent(context: Context, action: String, conv: String, n: Long): Intent =
            Intent(context, NotificationActions::class.java).setAction(action).putExtra(EXTRA_CONV, conv).putExtra(EXTRA_N, n)

        fun retryIntent(context: Context, conv: String, txn: String, text: String): Intent =
            Intent(context, NotificationActions::class.java).setAction(RETRY).putExtra(EXTRA_CONV, conv).putExtra(EXTRA_TXN, txn).putExtra(EXTRA_TEXT, text)
    }
}
