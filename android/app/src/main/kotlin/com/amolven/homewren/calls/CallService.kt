package com.amolven.homewren.calls

import android.Manifest
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import com.amolven.homewren.session.Chat
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.launch

/**
 * Keeps a call going with the screen off or the app in the background: a foreground service of type phoneCall (with
 * microphone, and camera while it's on), under the ongoing call's notification with Hang up. Started from the app on
 * screen (starting or answering a call always goes through it), stopped when the call ends.
 */
class CallService : Service() {
    private val scope = MainScope()
    private var types = -1

    override fun onCreate() {
        super.onCreate()
        val chat = Chat.get(this)
        if (!foreground(chat)) {
            stopSelf()
            return
        }
        scope.launch {
            chat.callManager.state.combine(chat.callManager.roomVersion) { s, _ -> s }.collect { s ->
                if (!s.active) {
                    stopSelf()
                } else {
                    foreground(chat)
                    if (Build.VERSION.SDK_INT < 33 ||
                        ContextCompat.checkSelfPermission(this@CallService, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED
                    ) {
                        NotificationManagerCompat.from(this@CallService).notify(Ringer.ONGOING_ID, chat.callManager.ringer.ongoing(chat, s))
                    }
                }
            }
        }
    }

    /** (Re)enters the foreground with the types the call needs now; false if Android refused. */
    private fun foreground(chat: Chat, force: Boolean = false): Boolean {
        val m = chat.callManager
        val want = wantedTypes(m)
        if (want == types && !force) return true
        val notification = m.ringer.ongoing(chat, m.state.value)
        for (t in attempts(want)) {
            if (runCatching { ServiceCompat.startForeground(this, Ringer.ONGOING_ID, notification, t) }.isSuccess) {
                types = want
                return true
            }
        }
        return false
    }

    private fun granted(permission: String) = ContextCompat.checkSelfPermission(this, permission) == PackageManager.PERMISSION_GRANTED

    private fun wantedTypes(m: CallManager): Int {
        var t = ServiceInfo.FOREGROUND_SERVICE_TYPE_PHONE_CALL
        if (Build.VERSION.SDK_INT >= 30) {
            if (granted(Manifest.permission.RECORD_AUDIO)) t = t or ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
            val camera = m.cameraOn()
            if (camera && granted(Manifest.permission.CAMERA)) t = t or ServiceInfo.FOREGROUND_SERVICE_TYPE_CAMERA
        }
        return t
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val chat = Chat.get(this)
        // Every start must be answered with startForeground, even when already in the foreground.
        if (!foreground(chat, force = true) || !chat.callManager.state.value.active) stopSelf()
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        scope.cancel()
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    companion object {
        /**
         * What to ask Android for, in turn: everything the call needs; without "phone call", if it won't treat the app
         * as one that places its own calls; and without microphone and camera, which it may refuse to an app that isn't
         * on screen: then the call goes on, and is heard as soon as the app is opened.
         */
        internal fun attempts(want: Int): List<Int> {
            val phone = ServiceInfo.FOREGROUND_SERVICE_TYPE_PHONE_CALL
            return listOf(want, want and phone.inv(), phone).filter { it != 0 }.distinct()
        }

        /** An ordinary start first, as for ChatService: a call that ends before the service is up must not end the app. */
        fun start(context: Context) {
            val service = Intent(context, CallService::class.java)
            runCatching { context.startService(service) }.onFailure { runCatching { ContextCompat.startForegroundService(context, service) } }
        }

        /** The camera went on or off: the service's types follow. */
        fun refresh(context: Context) = start(context)

        fun stop(context: Context) {
            context.stopService(Intent(context, CallService::class.java))
        }
    }
}
