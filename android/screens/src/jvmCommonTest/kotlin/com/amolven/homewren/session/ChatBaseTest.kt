// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.session

import coil3.PlatformContext
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.state.NotificationTracker
import com.amolven.homewren.core.thisDevice
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.newSingleThreadContext
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import kotlinx.coroutines.withContext
import java.io.File
import java.nio.file.Files
import kotlin.test.AfterTest
import kotlin.test.BeforeTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNotNull
import kotlin.test.assertNull

/** Starting the app with a session kept from last time, on Android and on the desktop. */
@OptIn(ExperimentalCoroutinesApi::class, kotlinx.coroutines.DelicateCoroutinesApi::class)
class ChatBaseTest {
    private val main = newSingleThreadContext("main")
    private val dir: File = Files.createTempDirectory("chatbase").toFile()

    @BeforeTest fun setUp() = Dispatchers.setMain(main)
    @AfterTest fun tearDown() {
        Dispatchers.resetMain()
        main.close()
        HostAllowlist.app.clear()
        dir.deleteRecursively()
    }

    private class Vault(var kept: SavedSession?) : SessionVault {
        override fun load() = kept
        override fun save(session: SavedSession) { kept = session }
        override fun clear() { kept = null }
        override var lastServer = ""
        override var lastUsername = ""
    }

    private object Quiet : MessageNotices {
        override fun show(thread: NotificationTracker.Thread, me: User, quiet: Boolean) {}
        override fun cancel(conv: String) {}
        override fun cancelAll() {}
        override fun notSent(conv: String, title: String, text: String, txn: String) {}
    }

    private class TestChat(vault: SessionVault, dir: File) : ChatBase(vault, dir) {
        /** Set after the parent's constructor, as every hook's state is: [begin] must not run before it. */
        private val networks = mutableListOf<NetPath?>()
        override val notices = Quiet
        override val images: PlatformContext get() = error("no images here")
        override fun watchNetwork(on: Boolean) {}
        override fun localNetworks() = networks
        override fun updateActivity() {}
        override fun warningsAcknowledged(key: String) = true
        override fun acknowledgeWarnings(key: String) {}
        override val deviceName = "test"
        override fun cleartextAllowed(host: String) = false
        init { begin() }
    }

    private val session = SavedSession(
        // Nothing listens on port 1: the session stays offline.
        origin = "https://127.0.0.1:1", api = "https://127.0.0.1:1/v1", token = "t", deviceId = "d_1", username = "heidi",
        user = User(addr = "heidi"), discovery = Discovery(hfcp = "0.1", api = "https://127.0.0.1:1/v1"),
    )

    @Test
    fun `a session kept from last time starts with the app, at its public address`() = runBlocking {
        val chat = withContext(main) { TestChat(Vault(session), dir) }
        withContext(main) {
            assertNotNull(chat.session, "the kept session is running")
            assertEquals("127.0.0.1:1", chat.reach.value?.at)
            assertEquals("127.0.0.1:1", chat.host)
        }
    }

    @Test
    fun `without a kept session the sign-in screen has nothing running`() = runBlocking {
        val chat = withContext(main) { TestChat(Vault(null), dir) }
        assertNull(chat.session)
        assertNull(chat.host)
    }

    @Test
    fun `signing out forgets the session here`() = runBlocking {
        val vault = Vault(session)
        val chat = withContext(main) { TestChat(vault, dir) }
        withContext(main) { chat.signOut() }
        assertNull(vault.kept)
        assertNull(chat.session)
        assertEquals(false, thisDevice.isEmpty())
    }
}
