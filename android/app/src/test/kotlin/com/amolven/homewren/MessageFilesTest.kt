// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren

import android.app.Application
import android.content.ComponentName
import android.content.Intent
import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.session.MessageFiles
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.io.IOException
import java.net.Proxy
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** A message's file goes to another app as a file, never as the server's address. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class MessageFilesTest {
    private val context = RuntimeEnvironment.getApplication()
    private val server = MockWebServer().apply { start() }
    private val files = MessageFiles(context, OkHttpClient.Builder().proxy(Proxy.NO_PROXY).build())

    @After fun done() {
        files.wipe()
        server.shutdown()
    }

    private fun ref(name: String?, id: String = "f_1") = FileRef(id, "text/plain", 5, name, url = server.url("/v1/f/x?sig=1").toString())

    @Test
    fun `fetched once and handed over with a right to read it`() = runBlocking {
        server.enqueue(MockResponse().setBody("scarf"))
        val file = files.fetch(ref("list.txt"))
        assertEquals("scarf", file.readText())
        assertEquals(file, files.fetch(ref("list.txt")))
        assertEquals(1, server.requestCount)
        val i = files.intent(ref("list.txt"), file)
        assertEquals("content", i.data!!.scheme)
        assertEquals("text/plain", i.type)
        assertTrue(i.flags and Intent.FLAG_GRANT_READ_URI_PERMISSION != 0)
        assertFalse("sig" in i.data.toString())
        files.wipe()
        assertFalse(file.exists())
    }

    @Test
    fun `a name can't lead anywhere else, and a failed one leaves nothing`() = runBlocking {
        server.enqueue(MockResponse().setBody("scarf"))
        val file = files.fetch(ref("../../databases/list.txt"))
        assertEquals("list.txt", file.name)
        assertEquals("f_1", file.parentFile!!.name)
        server.enqueue(MockResponse().setResponseCode(403))
        assertFailsWith<IOException> { files.fetch(ref("b.txt", "f_2")) }
        assertTrue(file.parentFile!!.parentFile!!.resolve("f_2").listFiles().orEmpty().isEmpty())
    }

    @Test
    fun `turning the phone keeps the screen as it is`() {
        val a = context.packageManager.getActivityInfo(ComponentName(context, MainActivity::class.java), PackageManager.GET_META_DATA)
        for (c in listOf(ActivityInfo.CONFIG_ORIENTATION, ActivityInfo.CONFIG_SCREEN_SIZE, ActivityInfo.CONFIG_SMALLEST_SCREEN_SIZE, ActivityInfo.CONFIG_SCREEN_LAYOUT)) {
            assertTrue(a.configChanges and c != 0, "$c")
        }
    }
}
