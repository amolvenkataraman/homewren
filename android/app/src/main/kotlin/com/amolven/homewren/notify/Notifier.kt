package com.amolven.homewren.notify

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationChannelGroup
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.Person
import androidx.core.app.RemoteInput
import androidx.core.content.ContextCompat
import com.amolven.homewren.MainActivity
import com.amolven.homewren.R
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.state.NotificationTracker
import com.amolven.homewren.session.MessageNotices

/**
 * The app's notifications: one MessagingStyle notification per conversation (sender names and text, inline Reply and
 * Mark read), and the background connection's quiet one. What should show is decided in core
 * ([NotificationTracker]); this only draws it.
 */
class Notifier(private val context: Context) : MessageNotices {
    private val manager = NotificationManagerCompat.from(context)

    init {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannelGroup(NotificationChannelGroup(GROUP_CHATS, "Chats & calls"))
        nm.createNotificationChannelGroup(NotificationChannelGroup(GROUP_BACKGROUND, "Background service"))
        nm.createNotificationChannel(NotificationChannel(MESSAGES, "Messages", NotificationManager.IMPORTANCE_HIGH).apply {
            group = GROUP_CHATS
            description = "New messages, one notification per conversation"
        })
        nm.createNotificationChannel(NotificationChannel(MESSAGES_QUIET, "Messages in do not disturb", NotificationManager.IMPORTANCE_LOW).apply {
            group = GROUP_CHATS
            description = "New messages while your status is Do not disturb: in the list only, no sound or pop-up"
            setSound(null, null)
            enableVibration(false)
        })
        nm.createNotificationChannel(NotificationChannel(CONNECTION, "Background connection (safe to hide)", NotificationManager.IMPORTANCE_MIN).apply {
            group = GROUP_BACKGROUND
            description = "Keeps your server connection alive in the background. You can turn this category off to hide the persistent notification while keeping message and call alerts."
            setShowBadge(false)
        })
    }

    private fun allowed(): Boolean =
        Build.VERSION.SDK_INT < 33 || ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    private fun idFor(conv: String): Int = 1000 + (conv.hashCode() and 0x3fffffff)

    private fun openIntent(conv: String?): PendingIntent {
        val intent = Intent(context, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            .apply { if (conv != null) putExtra(MainActivity.EXTRA_CONV, conv) }
        return PendingIntent.getActivity(context, conv?.let(::idFor) ?: 0, intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    override fun show(thread: NotificationTracker.Thread, me: User, quiet: Boolean) = show(thread, me, null, quiet)

    /** Shows (or updates) a conversation's notification; [replied] adds our own inline reply at the end. */
    fun show(thread: NotificationTracker.Thread, me: User, replied: String?, quiet: Boolean = false) {
        if (!allowed()) return
        val mePerson = Person.Builder().setName("You").setKey(me.addr).build()
        val style = NotificationCompat.MessagingStyle(mePerson)
        if (thread.group) {
            style.conversationTitle = thread.title
            style.isGroupConversation = true
        }
        for (line in thread.lines) {
            val sender = Person.Builder().setName(line.senderName).setKey(line.senderAddr).build()
            style.addMessage(NotificationCompat.MessagingStyle.Message(line.text, line.at, sender))
        }
        if (replied != null) style.addMessage(NotificationCompat.MessagingStyle.Message(replied, System.currentTimeMillis(), mePerson))
        val lastN = thread.lines.maxOfOrNull { it.n } ?: 0L

        val reply = NotificationCompat.Action.Builder(
            R.drawable.ic_notification, "Reply",
            PendingIntent.getBroadcast(
                context, idFor(thread.conv),
                NotificationActions.intent(context, NotificationActions.REPLY, thread.conv, lastN),
                // Mutable: Android writes the typed reply into it.
                PendingIntent.FLAG_UPDATE_CURRENT or (if (Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else 0),
            ),
        ).addRemoteInput(RemoteInput.Builder(NotificationActions.KEY_TEXT).setLabel("Reply").build())
            .setSemanticAction(NotificationCompat.Action.SEMANTIC_ACTION_REPLY)
            .setShowsUserInterface(false)
            .setAllowGeneratedReplies(false)
            .build()
        val markRead = NotificationCompat.Action.Builder(
            R.drawable.ic_notification, "Mark read",
            PendingIntent.getBroadcast(
                context, idFor(thread.conv) + 1,
                NotificationActions.intent(context, NotificationActions.MARK_READ, thread.conv, lastN),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            ),
        ).setSemanticAction(NotificationCompat.Action.SEMANTIC_ACTION_MARK_AS_READ).setShowsUserInterface(false).build()

        // Do not disturb (§6.12): the notification is still there, but makes no sound and doesn't pop up.
        val notification = NotificationCompat.Builder(context, if (quiet) MESSAGES_QUIET else MESSAGES)
            .setSmallIcon(R.drawable.ic_notification)
            .setColor(ContextCompat.getColor(context, R.color.ic_launcher_background))
            .setStyle(style)
            .setContentTitle(thread.title)
            .setContentText(thread.lines.lastOrNull()?.text ?: replied.orEmpty())
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setPriority(if (quiet) NotificationCompat.PRIORITY_LOW else NotificationCompat.PRIORITY_HIGH)
            .setSilent(quiet)
            .setContentIntent(openIntent(thread.conv))
            .setAutoCancel(true)
            .setOnlyAlertOnce(replied != null || thread.update)
            .setWhen(thread.lines.lastOrNull()?.at ?: System.currentTimeMillis())
            .setShowWhen(true)
            .addAction(reply)
            .addAction(markRead)
            .build()
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED ||
            Build.VERSION.SDK_INT < 33
        ) {
            manager.notify(idFor(thread.conv), notification)
        }
    }

    /**
     * A reply from a notification that the server doesn't have yet: the conversation's notification becomes "Not
     * sent: tap to retry", with the reply under it. Tapping retries with the same txn (no duplicate); the send also
     * keeps retrying in the background, and this goes once it lands.
     */
    override fun notSent(conv: String, title: String, text: String, txn: String) {
        if (!allowed()) return
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED ||
            Build.VERSION.SDK_INT < 33
        ) {
            manager.notify(idFor(conv), notSentNotification(conv, title, text, txn))
        }
    }

    /** The "Not sent" notification itself (also drawn on the computer for review). */
    fun notSentNotification(conv: String, title: String, text: String, txn: String): android.app.Notification {
        val retry = PendingIntent.getBroadcast(
            context, idFor(conv) + 2,
            NotificationActions.retryIntent(context, conv, txn, text),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        return NotificationCompat.Builder(context, MESSAGES)
            .setSmallIcon(R.drawable.ic_notification)
            .setColor(ContextCompat.getColor(context, R.color.ic_launcher_background))
            .setContentTitle(title)
            .setContentText(NOT_SENT)
            .setSubText("Your reply")
            .setStyle(NotificationCompat.BigTextStyle().bigText("$NOT_SENT\n\u201C$text\u201D"))
            .setCategory(NotificationCompat.CATEGORY_ERROR)
            .setPriority(NotificationCompat.PRIORITY_DEFAULT)
            .setSilent(true)
            .setContentIntent(retry)
            .setAutoCancel(false)
            .addAction(NotificationCompat.Action.Builder(R.drawable.ic_notification, "Retry", retry).setShowsUserInterface(false).build())
            .addAction(NotificationCompat.Action.Builder(R.drawable.ic_notification, "Open chat", openIntent(conv)).build())
            .build()
    }

    /** Says who waits, never what they wrote: that is nobody's to see before the yes (spec §6.13). */
    override fun approvals(text: String?) {
        if (text == null) return manager.cancel(APPROVALS_ID)
        if (Build.VERSION.SDK_INT >= 33 && ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
        manager.notify(
            APPROVALS_ID,
            NotificationCompat.Builder(context, MESSAGES)
                .setSmallIcon(R.drawable.ic_notification)
                .setColor(ContextCompat.getColor(context, R.color.ic_launcher_background))
                .setContentTitle("Someone new for your child")
                .setContentText(text)
                .setStyle(NotificationCompat.BigTextStyle().bigText(text))
                .setCategory(NotificationCompat.CATEGORY_SOCIAL)
                .setContentIntent(openIntent(null))
                .setAutoCancel(true)
                .build(),
        )
    }

    override fun cancel(conv: String) = manager.cancel(idFor(conv))

    /** Every message notification (the connection's stays while its service runs). */
    override fun cancelAll() {
        val nm = context.getSystemService(NotificationManager::class.java) ?: return
        for (n in nm.activeNotifications) if (n.id != CONNECTION_ID) nm.cancel(n.id)
    }

    /** The background connection's notification. */
    fun connection(state: ConnState): android.app.Notification =
        NotificationCompat.Builder(context, CONNECTION)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(
                when (state) {
                    ConnState.Live -> "Connected"
                    ConnState.Polling -> "Connected (long-polling)"
                    ConnState.Connecting -> "Connecting…"
                    ConnState.Offline -> "Offline, will reconnect"
                },
            )
            .setContentText("Keeps your server connection open so messages arrive with the app closed.")
            .setPriority(NotificationCompat.PRIORITY_MIN)
            .setCategory(NotificationCompat.CATEGORY_SERVICE)
            .setOngoing(true)
            .setShowWhen(false)
            .setSilent(true)
            .setContentIntent(openIntent(null))
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
            .build()

    fun updateConnection(state: ConnState) {
        if (!allowed()) return
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED ||
            Build.VERSION.SDK_INT < 33
        ) {
            manager.notify(CONNECTION_ID, connection(state))
        }
    }

    companion object {
        const val NOT_SENT = "Not sent: tap to retry"
        const val GROUP_CHATS = "chats"
        const val GROUP_BACKGROUND = "background"
        const val MESSAGES = "messages"
        const val MESSAGES_QUIET = "messages-quiet"
        const val CONNECTION = "connection"
        const val CONNECTION_ID = 1
        const val APPROVALS_ID = 2
    }
}
