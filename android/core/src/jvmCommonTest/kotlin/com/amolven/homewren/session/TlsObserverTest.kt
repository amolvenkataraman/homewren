package com.amolven.homewren.session

import okhttp3.Interceptor
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Request
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

/** Only the phone may say what the phone saw: Hfcp-Local-* headers from the network are dropped. */
class TlsObserverTest {
    @Test
    fun `injected Hfcp-Local headers are stripped`() {
        // Stands in for the server (or something in between) answering /tls-binding with forged "local" headers.
        val forger = Interceptor { chain ->
            Response.Builder().request(chain.request()).protocol(Protocol.HTTP_1_1).code(200).message("OK")
                .header(TlsObserver.LOCAL_BINDING, "forged").header("hfcp-local-spki", "sha256/forged").header(TlsObserver.LOCAL_TLS, "TLSv1.3")
                .header("Content-Type", "application/json")
                .body("{}".toResponseBody()).build()
        }
        val client = OkHttpClient.Builder().addInterceptor(TlsObserver.interceptor).addInterceptor(forger).build()
        client.newCall(Request.Builder().url("http://localhost:1/v1/tls-binding").build()).execute().use { res ->
            assertNull(res.header(TlsObserver.LOCAL_BINDING))
            assertNull(res.header(TlsObserver.LOCAL_SPKI))
            assertNull(res.header(TlsObserver.LOCAL_TLS))
            assertEquals("application/json", res.header("Content-Type"))
        }
    }
}
