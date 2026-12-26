// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core

import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.sync.ChatSession
import com.amolven.homewren.core.sync.SyncEngine
import io.ktor.client.HttpClient
import io.ktor.client.engine.okhttp.OkHttp
import io.ktor.client.plugins.HttpTimeout
import io.ktor.client.plugins.websocket.WebSockets
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import java.net.InetAddress
import java.net.ServerSocket
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.Executors
import kotlin.concurrent.thread
import kotlin.test.Test

/** A network that swallows everything: the connection stays open and nothing answers, not even the goodbye. */
class SilentServerTest {
    @Test
    fun `a socket that stops answering is given up at the missing pong, not after its closing handshake`() = runBlocking<Unit> {
        ServerSocket(0, 50, InetAddress.getByName("127.0.0.1")).use { server ->
            thread(isDaemon = true) {
                val s = server.accept()
                val key = generateSequence { s.getInputStream().line() }.takeWhile { it.isNotEmpty() }.toList()
                    .first { it.startsWith("Sec-WebSocket-Key:", ignoreCase = true) }.substringAfter(':').trim()
                val accept = Base64.getEncoder().encodeToString(MessageDigest.getInstance("SHA-1").digest((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").toByteArray()))
                val events = """{"op":"events","next":1,"events":[]}""".toByteArray()
                s.getOutputStream().run {
                    write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: $accept\r\n\r\n".toByteArray())
                    write(byteArrayOf(0x81.toByte(), events.size.toByte()) + events)
                    flush()
                }
                runCatching { while (true) server.accept() } // later tries hang too
            }
            val storeThread = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
            val (store, _) = withContext(storeThread) { recordedStore(Recorded.load()) }
            val http = HttpClient(OkHttp) { engine { config { proxy(java.net.Proxy.NO_PROXY) } }; install(WebSockets); install(HttpTimeout) }
            val timing = SyncEngine.Timing(pingMs = 100, pongTimeoutMs = 200, socketRetryWhilePollingMs = 60_000)
            val session = ChatSession(HfcpApi(http, "http://127.0.0.1:${server.localPort}/v1", "tok"), store, CoroutineScope(SupervisorJob() + Dispatchers.IO), storeThread, {}, timing)
            session.sync.start()
            try {
                withTimeout(5_000) { session.sync.state.first { it == ConnState.Live } }
                withTimeout(3_000) { session.sync.state.first { it != ConnState.Live } }
            } finally {
                session.sync.stop()
            }
        }
    }

    private fun java.io.InputStream.line(): String {
        val b = StringBuilder()
        while (true) { val c = read(); if (c < 0 || c == '\n'.code) return b.toString().trimEnd('\r'); b.append(c.toChar()) }
    }
}
