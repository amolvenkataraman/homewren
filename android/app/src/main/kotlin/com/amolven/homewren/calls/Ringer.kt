package com.amolven.homewren.calls

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationChannelGroup
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.media.AudioAttributes
import android.media.AudioManager
import android.media.RingtoneManager
import android.media.ToneGenerator
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.Person
import androidx.core.content.ContextCompat
import androidx.core.graphics.drawable.IconCompat
import coil3.SingletonImageLoader
import coil3.request.ImageRequest
import coil3.request.SuccessResult
import coil3.request.transformations
import coil3.toBitmap
import coil3.transform.CircleCropTransformation
import com.amolven.homewren.R
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.Phone
import com.amolven.homewren.session.Chat
import com.amolven.homewren.core.calls.Recordings
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * The sounds and notifications of calls: the incoming-call notification (CallStyle, full-screen over the lock screen,
 * the phone's ringtone looping through its channel), the ongoing call's notification for [CallService], and the
 * ringback tone the caller hears while it rings.
 */
class Ringer(private val context: Context) {
    private val manager = NotificationManagerCompat.from(context)
    private val scope = MainScope()
    private var tone: ToneGenerator? = null
    private val avatars = HashMap<String, Bitmap>()

    init {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannelGroup(NotificationChannelGroup(com.amolven.homewren.notify.Notifier.GROUP_CHATS, "Chats & calls"))
        nm.createNotificationChannel(NotificationChannel(RING, "Incoming calls", NotificationManager.IMPORTANCE_HIGH).apply {
            group = com.amolven.homewren.notify.Notifier.GROUP_CHATS
            description = "Rings for incoming voice and video calls"
            setSound(
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE),
                AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build(),
            )
            enableVibration(true)
            vibrationPattern = longArrayOf(0, 900, 700, 900, 700)
            lockscreenVisibility = Notification.VISIBILITY_PUBLIC
        })
        nm.createNotificationChannel(NotificationChannel(ONGOING, "Ongoing call", NotificationManager.IMPORTANCE_LOW).apply {
            group = com.amolven.homewren.notify.Notifier.GROUP_CHATS
            description = "Shown during a call, with Hang up"
            setShowBadge(false)
        })
    }

    private fun allowed(): Boolean =
        Build.VERSION.SDK_INT < 33 || ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    /** Who is calling, for the notification and the call screen: the caller's name, the group's title. */
    data class Caller(val name: String, val title: String?, val avatarUrl: String?, val avatarId: String?)

    /** For a call through a bridge: who passed it on, or the line it came in on (§10.11). */
    fun via(chat: Chat, c: Call): String? {
        if (!c.bridged) return null
        return Phone.transferredText(c, chat.store::personName).ifEmpty { null } ?: c.line?.let { "to ${it.label}" }
    }

    fun caller(chat: Chat, c: Call): Caller {
        val store = chat.store
        val e = store.entry(c.conv)
        val member = e?.let { store.memberOf(it, c.by) }
        val name = e?.let { store.nameIn(it, c.by) } ?: store.personName(c.by)
        return Caller(name, e?.takeIf { it.isGroup }?.let(store::title), member?.avatarUrl, member?.avatar)
    }

    private fun person(caller: Caller, icon: Bitmap?): Person =
        Person.Builder().setName(caller.name).setImportant(true).apply { if (icon != null) setIcon(IconCompat.createWithBitmap(icon)) }.build()

    /** Posts the incoming-call notification; the avatar is filled in once loaded (without ringing again). */
    fun showIncoming(chat: Chat, c: Call) {
        val caller = caller(chat, c)
        post(chat, c, caller, avatars[caller.avatarId ?: ""])
        val url = caller.avatarUrl ?: return
        val key = caller.avatarId ?: url
        if (avatars.containsKey(key)) return
        scope.launch {
            val request = ImageRequest.Builder(context).data(url).diskCacheKey("avatar:$key").memoryCacheKey("avatar:$key")
                .size(192).transformations(CircleCropTransformation()).build()
            val bitmap = (SingletonImageLoader.get(context).execute(request) as? SuccessResult)?.image?.toBitmap() ?: return@launch
            avatars[key] = bitmap
            if (chat.callManager.state.value.let { it.phase == CallManager.Phase.Incoming && it.call?.id == c.id }) post(chat, c, caller, bitmap)
        }
    }

    private fun post(chat: Chat, c: Call, caller: Caller, icon: Bitmap?) {
        if (!allowed()) return
        val decline = PendingIntent.getBroadcast(
            context, 10, CallActions.intent(context, CallActions.DECLINE), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val answer = PendingIntent.getActivity(
            context, 11, CallActivity.intent(context, CallActivity.ANSWER, video = c.video), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val screen = PendingIntent.getActivity(context, 12, CallActivity.intent(context), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val what = if (c.video) "Incoming video call" else "Incoming voice call"
        val n = NotificationCompat.Builder(context, RING)
            .setSmallIcon(R.drawable.ic_notification)
            .setStyle(NotificationCompat.CallStyle.forIncomingCall(person(caller, icon), decline, answer).setIsVideo(c.video))
            .setContentTitle(caller.name)
            .setContentText(listOfNotNull(what, caller.title ?: via(chat, c), Recordings.before(c, chat.store::isMe, chat.store::personName)).joinToString(" · "))
            .setCategory(NotificationCompat.CATEGORY_CALL)
            .setPriority(NotificationCompat.PRIORITY_MAX)
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
            .setFullScreenIntent(screen, true)
            .setContentIntent(screen)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setTimeoutAfter(com.amolven.homewren.core.calls.Calls.RING_MS)
            .build()
        // The ringtone loops until the notification goes (answered, declined, ended, timed out).
        n.flags = n.flags or Notification.FLAG_INSISTENT
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED || Build.VERSION.SDK_INT < 33) {
            manager.notify(INCOMING_ID, n)
        }
    }

    fun cancelIncoming() = manager.cancel(INCOMING_ID)

    /** The ongoing call's notification (the call service's): who, how long, Hang up. */
    fun ongoing(chat: Chat, s: CallManager.State): Notification {
        val c = s.call
        val e = chat.store.entry(s.conv)
        val title = e?.let(chat.store::title) ?: "Call"
        val person = Person.Builder().setName(title).setImportant(true).build()
        val hangUp = PendingIntent.getBroadcast(
            context, 13, CallActions.intent(context, CallActions.HANG_UP), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val screen = PendingIntent.getActivity(context, 14, CallActivity.intent(context), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val video = c?.video ?: (s.kind == "video")
        val status = when (s.phase) {
            CallManager.Phase.Connecting -> "Connecting…"
            CallManager.Phase.Outgoing -> c?.takeIf { it.bridged }?.let(Phone::remoteText) ?: "Ringing…"
            else -> if (video) "Video call" else "Voice call"
        }.let { kind -> s.recording?.let { "● Recording, " + Recordings.startedBy(it.by, chat.store::isMe, chat.store::personName) } ?: kind }
        return NotificationCompat.Builder(context, ONGOING)
            .setSmallIcon(R.drawable.ic_notification)
            .setStyle(NotificationCompat.CallStyle.forOngoingCall(person, hangUp).setIsVideo(video))
            .setContentTitle(title)
            .setContentText(status)
            // On the lock screen too: whoever holds the phone sees that the call is recorded (§6.9).
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
            .setCategory(NotificationCompat.CATEGORY_CALL)
            .setOngoing(true)
            .setSilent(true)
            .setContentIntent(screen)
            .setUsesChronometer(s.phase == CallManager.Phase.Live)
            .apply { if (s.since > 0) setWhen(s.since).setShowWhen(true) }
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
            .build()
    }

    /** The caller's "it's ringing" tone, in the call's audio stream. */
    fun startRingback() {
        if (tone != null) return
        tone = runCatching { ToneGenerator(AudioManager.STREAM_VOICE_CALL, 60).apply { startTone(ToneGenerator.TONE_SUP_RINGTONE) } }.getOrNull()
    }

    fun stopRingback() {
        tone?.let {
            runCatching { it.stopTone() }
            runCatching { it.release() }
        }
        tone = null
    }

    /**
     * The tone for a recording that starts, in the call's own audio so it comes out where the call does (earpiece,
     * speaker or headset). Returns once it has sounded; false when the phone couldn't play it (§6.9).
     */
    suspend fun recordingTone(): Boolean {
        val t = runCatching { ToneGenerator(AudioManager.STREAM_VOICE_CALL, 85) }.getOrNull() ?: return false
        try {
            return Recordings.soundTone { runCatching { t.startTone(ToneGenerator.TONE_PROP_PROMPT, 250) }.getOrDefault(false) }
        } finally {
            runCatching { t.release() }
        }
    }

    /** The one for a recording that ends: once, and lower. */
    fun recordingEndTone() {
        val t = runCatching { ToneGenerator(AudioManager.STREAM_VOICE_CALL, 85) }.getOrNull() ?: return
        scope.launch {
            runCatching { t.startTone(ToneGenerator.TONE_PROP_NACK, 250) }
            delay(350)
            runCatching { t.release() }
        }
    }

    companion object {
        const val RING = "calls"
        const val ONGOING = "call_ongoing"
        const val INCOMING_ID = 2
        const val ONGOING_ID = 3
    }
}
