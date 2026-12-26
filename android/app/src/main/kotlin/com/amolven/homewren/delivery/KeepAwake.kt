// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.delivery

import android.app.AlarmManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.PowerManager
import android.os.SystemClock
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.session.Chat

/**
 * What a connection needs from a phone that sleeps. A quiet connection needs nothing: the server's packets wake the
 * phone. But the app's own timers stand still while the processor sleeps, so without this
 *
 * - a connection that drops in the night would be made again only when something else happens to wake the phone:
 *   the processor stays on for a moment ([RECONNECT_MS]) after it drops, and no longer, so a server that is away for
 *   a day doesn't empty the battery;
 * - a connection that died without a word (the router restarted, Doze) would look fine until morning: an alarm asks
 *   the server every [CHECK_MS], also in Doze, and starts the service again if the system ended it.
 */
class KeepAwake(private val context: Context) {
    private val lock: PowerManager.WakeLock? = context.getSystemService(PowerManager::class.java)
        ?.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "homewren:connection")?.apply { setReferenceCounted(false) }
    private val alarms: AlarmManager? = context.getSystemService(AlarmManager::class.java)
    private var was: ConnState? = null
    @Volatile private var until = 0L

    val held: Boolean get() = lock?.isHeld == true

    /** Keeps the processor on for [ms] more, never less than it was already going to. */
    fun briefly(ms: Long) {
        val end = SystemClock.elapsedRealtime() + ms
        if (held && end <= until) return
        until = end
        runCatching { lock?.acquire(ms) }
    }

    /** How the connection stands now. */
    fun onState(state: ConnState) {
        val before = was
        was = state
        when {
            state == ConnState.Live || state == ConnState.Polling -> letGo()
            // Just dropped, or just started: worth staying awake for. Between further tries, not.
            before == null || before == ConnState.Live || before == ConnState.Polling -> briefly(RECONNECT_MS)
        }
    }

    /** A message is being taken in and its notification shown. */
    fun onMessage() = briefly(MESSAGE_MS)

    private fun letGo() {
        until = 0
        runCatching { if (held) lock?.release() }
    }

    private val alarm: PendingIntent
        get() = PendingIntent.getBroadcast(
            context, 0, Intent(context, Check::class.java), PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

    /** The next look at the connection; inexact, so the system can put it together with other wake-ups. */
    fun schedule() {
        runCatching { alarms?.setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, SystemClock.elapsedRealtime() + CHECK_MS, alarm) }
    }

    fun stop() {
        runCatching { alarms?.cancel(alarm) }
        was = null
        letGo()
    }

    /** The alarm. */
    class Check : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            val chat = Chat.get(context)
            if (chat.saved == null || !chat.settings.backgroundDelivery) return
            chat.awake.briefly(ANSWER_MS)
            chat.awake.schedule()
            Delivery.update(context) // the service may be gone; starting a running one does nothing
            chat.checkConnection()
        }
    }

    companion object {
        const val RECONNECT_MS = 60_000L
        const val MESSAGE_MS = 10_000L

        /** Longer than the engine waits for the answer to its ping, and to connect again after. */
        const val ANSWER_MS = 25_000L
        const val CHECK_MS = 15 * 60_000L
    }
}
