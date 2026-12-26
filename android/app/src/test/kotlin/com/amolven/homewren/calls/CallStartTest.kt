// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.calls

import android.app.Application
import android.os.Looper
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.session.Chat
import com.amolven.homewren.session.SavedSession
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** Calls that don't get as far as the media: hung up while the server was still being asked, or refused by it. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class CallStartTest {
    private val asked = CopyOnWriteArrayList<String>()
    private val answer = CountDownLatch(1)
    @Volatile private var status = 200
    private val server = MockWebServer().apply {
        dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                asked += request.path!!
                if (request.path!!.endsWith("/leave")) return MockResponse().setBody("{}")
                answer.await(10, TimeUnit.SECONDS)
                if (status != 200) return MockResponse().setResponseCode(status).setBody("""{"error":{"code":"internal","message":"no"}}""")
                return MockResponse().setHeader("Content-Type", "application/json")
                    .setBody("""{"call":{"id":"k_1","conv":"c_1","kind":"audio","by":"alice","state":"ringing"},"media":{"v":2,"ice_servers":[]}}""")
            }
        }
        start()
    }
    private val chat = Chat.get(RuntimeEnvironment.getApplication())
    private val calls = chat.callManager

    init {
        val origin = server.url("/").toString().trimEnd('/')
        val me = User(addr = "alice")
        chat.showForReview(SavedSession(origin, "$origin/v1", "t", "d_phone", "alice", me, Discovery("0.1", api = "$origin/v1")))
        HostAllowlist.app.signedIn(origin)
    }

    @After fun done() {
        chat.showForReview(null)
        server.shutdown()
    }

    private fun until(what: String, ok: () -> Boolean) {
        val end = System.nanoTime() + 10_000_000_000
        while (!ok()) {
            assertTrue(System.nanoTime() < end, "gave up waiting: $what; asked $asked, ${calls.state.value}")
            shadowOf(Looper.getMainLooper()).idle()
            Thread.sleep(20)
        }
    }

    private fun hungUpEarly(path: String) {
        until("the question") { path in asked }
        calls.hangUp()
        answer.countDown()
        until("the leave") { "/v1/calls/k_1/leave" in asked }
        repeat(20) { shadowOf(Looper.getMainLooper()).idle(); Thread.sleep(10) }
        assertEquals(CallManager.Phase.Idle, calls.state.value.phase)
        assertNull(calls.state.value.outcome)
    }

    @Test
    fun `a call that can't be set up says why, and offers to try again`() {
        status = 500
        answer.countDown()
        calls.start("c_1", "video")
        until("the end") { calls.state.value.phase == CallManager.Phase.Idle }
        val s = calls.state.value
        assertTrue("Couldn't connect the call" in s.outcome.orEmpty(), s.outcome)
        assertEquals("c_1", s.outcomeConv)
        assertEquals("video", s.outcomeKind)
        assertFalse("/v1/calls/k_1/leave" in asked)
    }

    @Test
    fun `starting a call`() {
        calls.start("c_1", "audio")
        hungUpEarly("/v1/conversations/c_1/call")
    }

    @Test
    fun `answering one`() {
        calls.join(Call("k_1", "c_1", "audio", "bob", "ringing"), video = false)
        hungUpEarly("/v1/calls/k_1/join")
    }
}
