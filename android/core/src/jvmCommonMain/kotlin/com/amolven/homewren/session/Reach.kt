package com.amolven.homewren.session

import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.Hfcp.configure
import com.amolven.homewren.core.api.HfcpApi
import com.amolven.homewren.core.api.ServerAddress
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.LocalRoute
import com.amolven.homewren.core.net.Routes
import com.amolven.homewren.core.net.ServerIdentity
import com.amolven.homewren.core.net.TlsCheck
import com.amolven.homewren.core.net.TlsPin
import com.amolven.homewren.core.net.TlsResult
import com.amolven.homewren.core.net.TlsSeen
import com.amolven.homewren.core.net.TlsStatement
import io.ktor.client.HttpClient
import io.ktor.client.engine.okhttp.OkHttp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runInterruptible
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import okhttp3.Call
import okhttp3.CertificatePinner
import okhttp3.ConnectionPool
import okhttp3.ConnectionSpec
import okhttp3.Dispatcher
import okhttp3.Dns
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.Interceptor
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.TlsVersion
import java.io.IOException
import java.net.InetAddress
import java.net.UnknownHostException
import java.security.SecureRandom
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import java.util.Base64
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLContext
import javax.net.ssl.X509TrustManager

/** A network the device can send over other than its default one: a Wi-Fi without internet, beside mobile data. */
interface NetPath {
    val sockets: javax.net.SocketFactory
}

/**
 * One way to the server that has been checked (spec §4.1): the client that trusts exactly that address, its API base,
 * and what the check found. [route] is null for the public address.
 */
class Way(
    val route: LocalRoute?,
    val origin: String,
    val api: String,
    val client: OkHttpClient,
    val ktor: HttpClient,
    val network: NetPath?,
    val tls: TlsResult?,
) {
    /** As shown to people. */
    val shown: String get() = route?.shown ?: origin.substringAfter("://")

    /** Ends what is still under way here: a request stuck on a network that has gone would hold a send up for long. */
    fun drop() = Reach.end(client)
}

/** Reaching one server at several addresses (spec §4.1): the clients for each kind, the check, and the choice. */
object Reach {
    /** How long a local address has to answer before the public one is considered too. */
    const val LOCAL_FIRST_MS = 700L

    /**
     * For a whole check: connecting (at most 4 s of it at a local address), TLS, two questions and a signature. On
     * one bar of signal each round trip is a second or more; an address where nothing answers is given up on earlier.
     */
    private const val PROBE_MS = 15_000L

    /** Where requests go now, and the public API prefix the server writes file URLs with. Null: signed out. */
    @Volatile var way: Way? = null
    @Volatile var publicApi: String = ""
    @Volatile var token: String? = null

    /** For images and downloads: a file URL is fetched at the address in use, with Bearer auth fallback. */
    val files = Call.Factory { request ->
        val w = way
        val url = request.url.toString()
        val here = if (w == null) url else Routes.fileUrl(url, publicApi, w.api)
        val tok = token
        val ownServer = (w != null && here.startsWith(w.api.trimEnd('/') + "/")) ||
            (publicApi.isNotEmpty() && url.startsWith(publicApi.trimEnd('/') + "/"))
        val req = request.newBuilder().apply {
            if (here != url) url(here)
            if (ownServer && !tok.isNullOrEmpty() && request.header("Authorization") == null) {
                header("Authorization", "Bearer $tok")
            }
        }.build()
        // Only this server's own files go to the local client; it would refuse anything else.
        if (w?.route == null || !here.startsWith(w.api.trimEnd('/') + "/")) Http.okhttp.newCall(req)
        else w.client.newCall(req)
    }

    // ---------------------------------------------------------------- clients

    /** Accepts a certificate only by its public key: names, dates and authorities say nothing on a private address. */
    @Suppress("CustomX509TrustManager") // Android lint: the pinned key is the check
    private class PinnedKeys(private val spki: Collection<String>) : X509TrustManager {
        /** Something else answered with a certificate of its own. */
        @Volatile var refused = false
        override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) = throw CertificateException("not a server")
        override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {
            val leaf = chain?.firstOrNull() ?: throw CertificateException("no certificate")
            if (CertificatePinner.pin(leaf) !in spki) {
                refused = true
                throw CertificateException("this isn't the server's certificate")
            }
        }
        override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
    }

    /** Remembers the certificate's key and refuses it: the handshake ends there, and nothing is sent. */
    @Suppress("CustomX509TrustManager") // Android lint: the pinned key is the check
    private class Looking : X509TrustManager {
        @Volatile var spki: String? = null
        override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) = throw CertificateException("not a server")
        override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {
            spki = chain?.firstOrNull()?.let { CertificatePinner.pin(it) }
            throw CertificateException("only looking")
        }
        override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
    }

    private fun OkHttpClient.Builder.trust(tm: X509TrustManager) = apply {
        val ctx = SSLContext.getInstance("TLS").apply { init(null, arrayOf(tm), null) }
        sslSocketFactory(ctx.socketFactory, tm)
        hostnameVerifier { _, _ -> true } // the key is the identity (PinnedKeys); an address proves nothing
        connectionSpecs(listOf(ConnectionSpec.Builder(ConnectionSpec.RESTRICTED_TLS).tlsVersions(TlsVersion.TLS_1_3).build()))
    }

    /** A client of its own for [origin] and nowhere else, on [network] when given (a Wi-Fi without internet). */
    private fun base(origin: HttpUrl, network: NetPath?): OkHttpClient.Builder = Http.okhttp.newBuilder()
        .dispatcher(Dispatcher())
        .connectionPool(ConnectionPool(4, 5, TimeUnit.MINUTES))
        .proxy(java.net.Proxy.NO_PROXY)
        .connectTimeout(4, TimeUnit.SECONDS)
        .apply {
            if (network != null) socketFactory(network.sockets)
            interceptors().add(0, Interceptor { chain ->
                val u = chain.request().url
                if (u.scheme != origin.scheme || u.host != origin.host || u.port != origin.port) throw IOException("Refused: not the server's local address.")
                chain.proceed(chain.request())
            })
        }

    internal fun pinnedClient(origin: String, spki: Collection<String>, network: NetPath? = null): OkHttpClient =
        base(origin.toHttpUrl(), network).trust(PinnedKeys(spki)).build()

    /** Ends a client made for one address, with the connections it kept. */
    internal fun end(client: OkHttpClient) {
        client.dispatcher.cancelAll()
        Thread({ client.connectionPool.evictAll() }, "homewren-drop").start() // closing sockets writes to them
    }

    /** The public name at a local IP address: only where to dial changes; the name and certificate checks don't. */
    internal fun publicCertClient(route: LocalRoute, network: NetPath? = null): OkHttpClient {
        val origin = route.url.toHttpUrl()
        val ip = InetAddress.getByName(route.connectHost) // an address (Routes.usable), so nothing is looked up
        return base(origin, network).dns(object : Dns {
            override fun lookup(hostname: String): List<InetAddress> = if (hostname == origin.host) listOf(ip) else throw UnknownHostException(hostname)
        }).build()
    }

    fun ktor(client: OkHttpClient) = HttpClient(OkHttp) {
        engine { preconfigured = client }
        configure(HostAllowlist.app)
    }

    /**
     * The last look around was told "not permitted" by the phone itself: a VPN that doesn't let apps go around it, or
     * Android's "Block connections without VPN". Not the server's fault, and the person can fix it.
     */
    @Volatile var forbidden = false

    internal fun isForbidden(e: Throwable): Boolean = generateSequence(e) { it.cause }.take(8).any {
        val m = it.message.orEmpty()
        "EPERM" in m || "EACCES" in m || "Operation not permitted" in m || "Permission denied" in m
    }

    // ---------------------------------------------------------------- the check

    /** What `GET /tls-binding` gave: the statement (null: something else came in its place) and this phone's side. */
    class Asked(val statement: TlsStatement?, val seen: TlsSeen)

    /** Asks where this connection's TLS ends; no token goes along. Throws IOException when nothing answered. */
    fun ask(client: OkHttpClient, api: String): Asked {
        val nonce = Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(18).also(SecureRandom()::nextBytes))
        return client.newCall(Request.Builder().url(api.trimEnd('/') + "/tls-binding?nonce=$nonce").build()).execute().use { res ->
            val st = if (res.isSuccessful) {
                val body = res.body?.string().orEmpty() // a dropped connection here throws, and isn't "blocked"
                runCatching { Hfcp.json.decodeFromString(TlsStatement.serializer(), body) }.getOrNull()
            } else {
                null
            }
            // This phone's side of that very connection (spec §5.4): the host it asked, the TLS version, binding and
            // leaf pin (none of them for plain HTTP), and its clock.
            val url = res.request.url
            val host = if (url.port == HttpUrl.defaultPort(url.scheme)) url.host else "${url.host}:${url.port}"
            Asked(
                st,
                TlsSeen(
                    host, res.header(TlsObserver.LOCAL_TLS), res.header(TlsObserver.LOCAL_BINDING), res.header(TlsObserver.LOCAL_SPKI),
                    System.currentTimeMillis() / 1000, nonce,
                ),
            )
        }
    }

    /**
     * [route] on [network], if this phone's server is what answers there; null otherwise. Sends no token.
     *
     * An unexpected certificate at a pinned address is usually another device on another network. It can also be the
     * server with a new one (the operator's own files, renewed with a new key), so it gets to prove the server's
     * long-term key, as at a first sign-in, before the phone gives up on it.
     */
    suspend fun probe(route: LocalRoute, pin: TlsPin, network: NetPath? = null): Way? = withContext(Dispatchers.IO) {
        val keys = PinnedKeys(route.spki)
        answers(route, pin, network, keys)?.let { return@withContext it }
        if (!route.pinned || !keys.refused) return@withContext null
        val now = try {
            withTimeoutOrNull(PROBE_MS) { identify(route.url, pin.key, network) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            null
        } ?: return@withContext null
        answers(route.copy(spki = listOf(now.spki)), pin, network, PinnedKeys(listOf(now.spki)))
    }

    private suspend fun answers(route: LocalRoute, pin: TlsPin, network: NetPath?, keys: PinnedKeys): Way? = withContext(Dispatchers.IO) {
        val client = try {
            if (route.pinned) base(route.url.toHttpUrl(), network).trust(keys).build() else publicCertClient(route, network)
        } catch (e: Exception) {
            return@withContext null
        }
        var way: Way? = null
        try {
            way = withTimeoutOrNull(PROBE_MS) {
                val http = ktor(client)
                val api = HfcpApi.discover(http, ServerAddress(route.url)).api
                if (ServerAddress.parse(api)?.origin != route.url) return@withTimeoutOrNull null // only here, never elsewhere
                val asked = runInterruptible { ask(client, api) }
                val tls = Routes.check(route, asked.statement, pin, Ed25519::verify, asked.seen) ?: return@withTimeoutOrNull null
                Way(route, route.url, api, client, http, network, tls)
            }
            way
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (isForbidden(e)) forbidden = true
            null
        } finally {
            if (way == null) end(client)
        }
    }

    /**
     * The public address, if it answers and is this phone's server. Its certificate is checked as always; a statement
     * naming another key keeps the app off it, and what else the check finds is the lock's to show (§5.4).
     */
    suspend fun probePublic(origin: String, api: String, pin: TlsPin?): Way? = withContext(Dispatchers.IO) {
        try {
            withTimeoutOrNull(PROBE_MS) {
                val key = runInterruptible { ask(Http.okhttp, api) }.statement?.key.orEmpty()
                if (pin != null && key.isNotEmpty() && key != pin.key) null else publicWay(origin, api)
            }
        } catch (e: IOException) {
            null
        }
    }

    fun publicWay(origin: String, api: String) = Way(null, origin, api, Http.okhttp, Http.ktor, null, null)

    /**
     * The best way to the server now (§4.1 "Using them"): a local address if one answers within [LOCAL_FIRST_MS],
     * else whichever answers first. [networks] are the ones worth trying local addresses on (null: the default one).
     * Null when nothing answers. Without the default network among them (mobile data), the addresses that can work
     * there are tried on it too ([Routes.anywhere]).
     */
    suspend fun pick(s: SavedSession, networks: List<NetPath?>): Way? {
        forbidden = false
        return choose(
            // The Wi-Fi itself a moment before the VPN: at home, both may lead to the server while the internet is up,
            // but only one still does when it goes.
            locals = s.tlsPin?.let { pin ->
                val elsewhere = if (null in networks) emptyList() else s.routes.filter { Routes.anywhere(it, s.origin) }
                networks.flatMapIndexed { i, n -> s.routes.map { r -> suspend { delay(i * 250L); probe(r, pin, n) } } } +
                    elsewhere.map { r -> suspend { delay(networks.size * 250L); probe(r, pin, null) } }
            }.orEmpty(),
            public = { probePublic(s.origin, s.api, s.tlsPin) },
        )
    }

    /** The choice itself, apart from the network. */
    internal suspend fun <T : Any> choose(locals: List<suspend () -> T?>, public: suspend () -> T?): T? = coroutineScope {
        val first = CompletableDeferred<T?>()
        val head = CompletableDeferred<Unit>() // the local addresses' head start is over
        val racing = launch {
            val near = locals.map { probe -> async { probe()?.let { first.complete(it) } } }
            val far = async {
                head.await()
                public()?.let { first.complete(it) }
            }
            launch { delay(LOCAL_FIRST_MS); head.complete(Unit) }
            near.awaitAll()
            head.complete(Unit) // no local address answered: no need to wait
            far.await()
            first.complete(null)
        }
        first.await().also { racing.cancel() }
    }

    // ---------------------------------------------------------------- the first time

    /**
     * Who answers at [origin], whose certificate no authority vouches for (§4.1 "Trusting a pinned address"): reads
     * the certificate's key in a handshake it abandons, connects again accepting only that, and takes the server's key
     * from a statement that covers this very connection. Nothing is trusted yet: the person compares the
     * fingerprint, or [expected] (a pairing code's key) must match.
     */
    suspend fun identify(origin: String, expected: String? = null, network: NetPath? = null): ServerIdentity = withContext(Dispatchers.IO) {
        val looking = Looking()
        val look = base(origin.toHttpUrl(), network).trust(looking).build()
        try {
            runInterruptible { look.newCall(Request.Builder().url("$origin/").head().build()).execute().close() }
        } catch (e: IOException) {
            if (looking.spki == null) throw e
        } finally {
            end(look)
        }
        val spki = looking.spki ?: throw IOException("No certificate.")
        val route = LocalRoute(LocalRoute.PINNED, origin, spki = listOf(spki))
        val client = pinnedClient(origin, route.spki, network)
        val asked = try {
            val api = HfcpApi.discover(ktor(client), ServerAddress(origin)).api
            if (ServerAddress.parse(api)?.origin != origin) throw NotVerifiedException()
            runInterruptible { ask(client, api) }
        } finally {
            end(client)
        }
        val key = asked.statement?.key.orEmpty()
        val fingerprint = Ed25519.fingerprint(key) ?: throw NotVerifiedException()
        if (expected != null && expected != key) {
            throw NotVerifiedException("Another server answers at ${origin.substringAfter("://")}, not the one the pairing code is for.")
        }
        Routes.check(route, asked.statement, TlsPin(key, fingerprint), Ed25519::verify, asked.seen, known = false)
            ?.takeIf { it.check == TlsCheck.EndToEnd } ?: throw NotVerifiedException()
        ServerIdentity(origin, key, fingerprint, spki)
    }
}

/** The server at an address couldn't prove who it is: something else answers there, or sits in between. */
class NotVerifiedException(
    message: String = "Couldn't check this server: something else may be answering at this address.",
) : IllegalArgumentException(message)
