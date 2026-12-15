package com.amolven.hcp.delivery

import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import com.amolven.hcp.notify.Notifier
import com.amolven.hcp.session.Chat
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
        val type = when {
            Build.VERSION.SDK_INT >= 34 -> ServiceInfo.FOREGROUND_SERVICE_TYPE_REMOTE_MESSAGING
            Build.VERSION.SDK_INT >= 29 -> ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
            else -> 0
        }
        val started = runCatching {
            ServiceCompat.startForeground(this, Notifier.CONNECTION_ID, notifier.connection(chat.conn.value), type)
        }.isSuccess
        if (!started || chat.saved == null) {
            stopSelf()
            return
        }
        chat.hold(HOLD)
        scope.launch { chat.conn.collect { notifier.updateConnection(it) } }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (Chat.get(this).saved == null) stopSelf()
        return START_STICKY
    }

    override fun onDestroy() {
        scope.cancel()
        Chat.get(this).release(HOLD)
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    companion object {
        private const val HOLD = "service"

        fun start(context: Context) {
            // Starting a foreground service is allowed from the app on screen, at boot and after an update; refused
            // otherwise (Android 12+), in which case the next app start starts it.
            runCatching { ContextCompat.startForegroundService(context, Intent(context, ChatService::class.java)) }
        }

        fun stop(context: Context) {
            context.stopService(Intent(context, ChatService::class.java))
        }
    }
}
