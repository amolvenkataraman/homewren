package com.amolven.homewren.delivery

import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import com.amolven.homewren.notify.Notifier
import com.amolven.homewren.session.Chat
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch

/**
 * Keeps the WebSocket open while the app is closed, so new messages notify without any push service. A foreground
 * service (Android 14+: type remoteMessaging, made for this; Android 10–13: dataSync) under a low-importance
 * notification that says how the connection stands. The connection itself (backoff, ping, reconnecting when the
 * network comes back) is the session's; the service only holds it open.
 */
class ChatService : Service() {
    private val scope = MainScope()

    override fun onCreate() {
        super.onCreate()
        val chat = Chat.get(this)
        val notifier = chat.notifier
        val type = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_REMOTE_MESSAGING else ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
        starting = false
        up = true
        val started = runCatching {
            ServiceCompat.startForeground(this, Notifier.CONNECTION_ID, notifier.connection(chat.conn.value), type)
        }.isSuccess
        if (!started || !wanted(chat)) {
            stopSelf()
            return
        }
        chat.hold(HOLD)
        chat.awake.schedule()
        scope.launch {
            chat.conn.collect {
                notifier.updateConnection(it)
                chat.awake.onState(it)
            }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (!wanted(Chat.get(this))) stopSelf()
        return START_STICKY
    }

    override fun onDestroy() {
        scope.cancel()
        up = false
        val chat = Chat.get(this)
        chat.release(HOLD)
        if (!wanted(chat)) chat.awake.stop() // else the alarm stays: it brings a service the system ended back
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    companion object {
        private const val HOLD = "service"

        /** Asked for, and not yet in [onCreate]: ending it now would be a crash ("did not then call startForeground"). */
        @Volatile private var starting = false
        @Volatile private var up = false

        private fun wanted(chat: Chat) = chat.saved != null && chat.settings.backgroundDelivery

        /**
         * With the app on screen an ordinary start is allowed, and promises nothing. startForegroundService does: a
         * phone too busy to get to [onCreate] in time (just started, just updated) would end the app for it. So
         * that is for when only it is allowed: at boot, after an update, from the alarm. Refused otherwise (Android
         * 12+), and then the next time the app is opened starts it.
         */
        fun start(context: Context) {
            if (up) return
            val service = Intent(context, ChatService::class.java)
            runCatching { context.startService(service) }.onFailure {
                runCatching { ContextCompat.startForegroundService(context, service) }.onSuccess { starting = true }
            }
        }

        fun stop(context: Context) {
            if (starting) return // it sees in a moment that it isn't wanted, and ends itself
            context.stopService(Intent(context, ChatService::class.java))
        }
    }
}
