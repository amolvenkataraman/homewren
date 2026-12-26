// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.delivery

import android.app.AlarmManager
import android.app.Application
import android.os.SystemClock
import com.amolven.homewren.core.state.ConnState
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.time.Duration
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The phone stays awake for the connection only as long as it must, and looks after it while it sleeps. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class KeepAwakeTest {
    private val context = RuntimeEnvironment.getApplication()
    private val awake = KeepAwake(context)

    @Test
    fun `a quiet connection lets the phone sleep`() {
        awake.onState(ConnState.Connecting)
        assertTrue(awake.held)
        awake.onState(ConnState.Live)
        assertFalse(awake.held)
    }

    @Test
    fun `a dropped connection keeps the phone awake for a minute, however long the server is away`() {
        awake.onState(ConnState.Live)
        awake.onState(ConnState.Connecting)
        assertTrue(awake.held)
        shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMillis(KeepAwake.RECONNECT_MS + 1_000))
        assertFalse(awake.held)
        awake.onState(ConnState.Offline)
        awake.onState(ConnState.Connecting)
        assertFalse(awake.held, "further tries don't hold it")
    }

    @Test
    fun `a message has time to become a notification, and doesn't cut a longer hold short`() {
        awake.onState(ConnState.Live)
        awake.onMessage()
        assertTrue(awake.held)
        shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMillis(KeepAwake.MESSAGE_MS + 1_000))
        assertFalse(awake.held)
        awake.briefly(30_000)
        awake.onMessage()
        shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMillis(20_000))
        assertTrue(awake.held)
    }

    @Test
    fun `the connection is looked at in Doze too, until the service ends`() {
        val alarms = shadowOf(context.getSystemService(AlarmManager::class.java))
        awake.schedule()
        val a = assertNotNull(alarms.peekNextScheduledAlarm())
        assertTrue(a.isAllowWhileIdle)
        assertEquals(AlarmManager.ELAPSED_REALTIME_WAKEUP, a.type)
        assertTrue(a.triggerAtMs - SystemClock.elapsedRealtime() in 1..KeepAwake.CHECK_MS)
        awake.schedule()
        assertEquals(1, alarms.scheduledAlarms.size)
        awake.stop()
        assertNull(alarms.peekNextScheduledAlarm())
    }
}
