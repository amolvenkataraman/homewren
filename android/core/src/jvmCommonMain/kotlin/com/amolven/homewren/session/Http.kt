package com.amolven.homewren.session

import com.amolven.homewren.core.api.Hfcp.configure
import com.amolven.homewren.core.net.ForeignHostException
import com.amolven.homewren.core.net.HostAllowlist
import io.ktor.client.HttpClient
import io.ktor.client.engine.okhttp.OkHttp
import okhttp3.Interceptor
import okhttp3.OkHttpClient
import okhttp3.Response
import java.util.concurrent.TimeUnit

/**
 * Process-wide HTTP, as Nilaya's `Shared`: one OkHttp client (one connection pool) for the API, the WebSocket (which
 * also carries calls' signalling) and images. Every request on it, WebSocket upgrades included, passes [AllowlistInterceptor] first.
 */
object Http {
    val okhttp: OkHttpClient by lazy {
        OkHttpClient.Builder().withDeviceTrust()
            .addInterceptor(AllowlistInterceptor(HostAllowlist.app))
            // Sees each TLS handshake: which hosts' certificates come from a CA installed on the phone (the lock).
            .addNetworkInterceptor(TlsObserver.interceptor)
            // No redirects: a redirect would open a connection the interceptor never saw. HFCP servers don't send any.
            .followRedirects(false)
            .followSslRedirects(false)
            .connectTimeout(10, TimeUnit.SECONDS)
            // Long-polls hold for 30 s; WebSockets clear the read timeout after the upgrade.
            .readTimeout(60, TimeUnit.SECONDS)
            .build()
    }

    /** The API's Ktor client on [okhttp], with core's own allowlist check too. Never closed: that would shut the shared pool down. */
    val ktor: HttpClient by lazy {
        HttpClient(OkHttp) {
            engine { preconfigured = okhttp }
            configure(HostAllowlist.app)
        }
    }
}

/**
 * "A secure channel, not a wiretap": refuses, before anything is sent, any request to a host that isn't the
 * signed-in server's or its media server's (before sign-in: the typed host), and logs it. The client follows no
 * redirects, so the URL checked here is the only one a call connects to.
 */
class AllowlistInterceptor(private val allowlist: HostAllowlist) : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val url = chain.request().url.toString()
        try {
            allowlist.check(url) // ThirdPartyHostException for a listed host, ForeignHostException for any other
        } catch (e: ForeignHostException) {
            note(TAG, "${e.message} ($allowlist)")
            throw e
        }
        return chain.proceed(chain.request())
    }

    companion object {
        const val TAG = "HomewrenAllowlist"
    }
}
