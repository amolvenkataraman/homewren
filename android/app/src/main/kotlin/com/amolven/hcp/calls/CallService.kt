package com.amolven.hcp.calls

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
import com.amolven.hcp.session.Chat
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
        // If Android won't treat the app as one that places its own calls, fall back to microphone (and camera) only.
        for (t in listOf(want, want and ServiceInfo.FOREGROUND_SERVICE_TYPE_PHONE_CALL.inv())) {
            if (runCatching { ServiceCompat.startForeground(this, Ringer.ONGOING_ID, notification, t) }.isSuccess) {
                types = want
                return true
            }
        }
        return false
    }

    private fun granted(permission: String) = ContextCompat.checkSelfPermission(this, permission) == PackageManager.PERMISSION_GRANTED

    private fun wantedTypes(m: CallManager): Int {
        if (Build.VERSION.SDK_INT < 29) return 0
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
        fun start(context: Context) {
            runCatching { ContextCompat.startForegroundService(context, Intent(context, CallService::class.java)) }
        }

        /** The camera went on or off: the service's types follow. */
        fun refresh(context: Context) = start(context)

        fun stop(context: Context) {
            context.stopService(Intent(context, CallService::class.java))
        }
    }
}
