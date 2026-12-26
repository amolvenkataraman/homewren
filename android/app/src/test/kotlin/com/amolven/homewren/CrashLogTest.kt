package com.amolven.homewren

import android.app.Application
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

/** The app's own crash log: traces only (never an exception's message), the last few, small enough to send. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class CrashLogTest {
    @Test
    fun `a crash is recorded without its message, and only the last few are kept`() {
        val app = RuntimeEnvironment.getApplication()
        CrashLog.clear(app)
        val before = Thread.getDefaultUncaughtExceptionHandler()
        var passedOn = 0
        Thread.setDefaultUncaughtExceptionHandler { _, _ -> passedOn++ }
        try {
            CrashLog.install(app)
            val handler = Thread.getDefaultUncaughtExceptionHandler()!!
            repeat(CrashLog.KEEP + 2) { i ->
                val e = IllegalStateException("token=hfcp_secret_$i and the text Dinner at 7?", java.io.IOException("https://chat.example/v1/media/x?sig=abc"))
                handler.uncaughtException(Thread.currentThread(), e)
            }
            assertEquals(CrashLog.KEEP + 2, passedOn, "the platform's handler still runs")
            val log = CrashLog.read(app)!!
            assertEquals(CrashLog.KEEP, CrashLog.count(log))
            assertTrue("java.lang.IllegalStateException" in log && "Caused by: java.io.IOException" in log)
            assertTrue("\tat " in log, "frames are kept")
            for (secret in listOf("hfcp_secret", "Dinner", "sig=abc", "token=")) assertFalse(secret in log, "the log must not contain $secret")
            assertTrue(log.length <= CrashLog.MAX_CHARS)
            assertTrue(CrashLog.message(app, log).length < 16_000, "fits in one message (the server's limit is 16,000)")
        } finally {
            Thread.setDefaultUncaughtExceptionHandler(before)
            CrashLog.clear(app)
        }
        assertNull(CrashLog.read(app))
    }
}
