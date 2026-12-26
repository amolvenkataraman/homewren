// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.calls

import android.app.Application
import android.content.Context
import android.media.AudioManager
import android.os.Looper
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.runBlocking
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.IOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Android's sound service can keep the app waiting; the call's screen doesn't wait with it. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class SlowSoundTest {
    private val am = RuntimeEnvironment.getApplication().getSystemService(Context.AUDIO_SERVICE) as AudioManager

    private fun AudioRouter.settle() {
        val done = CountDownLatch(1)
        handler.post { done.countDown() }
        assertTrue(done.await(10, TimeUnit.SECONDS))
    }

    @Test
    fun `starting and ending a call's sound never waits on the screen's thread`() {
        val busy = CountDownLatch(1)
        val router = AudioRouter(RuntimeEnvironment.getApplication()) {}
        router.handler.post { busy.await(10, TimeUnit.SECONDS) }
        router.start(video = false)
        assertEquals(AudioManager.MODE_NORMAL, am.mode)
        assertNull(router.selected)
        busy.countDown()
        router.settle()
        assertEquals(AudioManager.MODE_IN_COMMUNICATION, am.mode)
        assertTrue(AudioDevice.Speakerphone in router.available)
        router.stop()
        router.settle()
        assertEquals(AudioManager.MODE_NORMAL, am.mode)
        assertNull(router.selected)
        // A tap on the picker that comes after the call ended changes nothing.
        router.select(AudioDevice.Speakerphone)
        router.settle()
        assertNull(router.selected)
        shadowOf(Looper.getMainLooper()).idle()
    }

    @Test
    fun `a phone whose sound doesn't start gives the call up`() {
        val thread = Executors.newSingleThreadExecutor()
        val scope = CoroutineScope(SupervisorJob() + thread.asCoroutineDispatcher())
        val stuck = CountDownLatch(1)
        runBlocking {
            assertNull(scope.within(50) { stuck.await(10, TimeUnit.SECONDS) })
            stuck.countDown()
            assertEquals("ready", scope.within(10_000) { "ready" })
            assertEquals("no", assertFailsWith<IOException> { scope.within<Unit>(10_000) { throw IOException("no") } }.message)
        }
        thread.shutdown()
    }
}
