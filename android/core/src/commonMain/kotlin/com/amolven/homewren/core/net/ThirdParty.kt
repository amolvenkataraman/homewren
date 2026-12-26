package com.amolven.homewren.core.net

import com.amolven.homewren.core.api.BlockedHost
import com.amolven.homewren.core.api.BlockedHosts
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.HostCategory
import com.amolven.homewren.core.api.ThirdPartyWarning
import com.amolven.homewren.core.builtInThirdPartyJson
import kotlin.concurrent.Volatile
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

/**
 * Spec §5.4: third parties, in two severities. The union of the list built into the app (spec/third-party-hosts.json
 * at build time) and the signed-in server's `GET /blocked-hosts` (its admin's additions too). An entry matches that
 * domain and every subdomain.
 *
 * - **refuse** (vendor push, hosted messaging, big-tech platforms, public STUN/TURN and hosted media such as LiveKit
 *   Cloud, telemetry, CDNs, hosted AI, big-tech services): refused like plaintext, whatever else allows them.
 * - **warn** (tunnels and VPN relays such as Tailscale or Cloudflare Tunnel, third-party hosting, cloud
 *   infrastructure): the operator's own choice, so allowed, but the person is told who is in the path.
 *
 * Each category also has a level, the lock it sets: `middleman` (amber) when the provider keeps TLS end to end and
 * sees only who connects and when (Tailscale, ngrok TCP), `compromised` (red) when it terminates TLS and can read every
 * message (Cloudflare's proxy and Tunnel, ngrok HTTP, CDNs, app hosting). Warned either way: allowed, not secure.
 *
 * The [HostAllowlist] (the server's origin and its media host only) stays the primary rule either way.
 */
class ThirdPartyList(builtInJson: () -> String) {
    private class Parsed(val version: String, val categories: Map<String, HostCategory>, val hosts: Map<String, BlockedHost>)

    private val builtIn: Parsed by lazy { parseSpec(builtInJson()) }

    @Volatile
    private var serverList: BlockedHosts? = null

    @Volatile
    private var serverMap: Map<String, BlockedHost> = emptyMap()

    /** The built-in list's version (`2026-12-14.2`). */
    val builtInVersion: String get() = builtIn.version

    /** The server's list as last fetched (kept in the cache), or null. */
    val server: BlockedHosts? get() = serverList

    /** The list version to show: the server's when it has sent one, else the built-in one. */
    val version: String get() = serverList?.version?.takeIf { it.isNotBlank() } ?: builtInVersion

    /** How many hosts are listed (the union), and how many of them are refused outright. */
    val size: Int get() = (builtIn.hosts.keys + serverMap.keys).size
    val refusedCount: Int get() = (builtIn.hosts.keys + serverMap.keys).count { match(it)?.refuse == true }

    /** Hosts only the server's list has (its admin's additions, or a newer spec). */
    val extra: Int get() = serverMap.keys.count { it !in builtIn.hosts }

    /**
     * Whether [category]'s providers terminate TLS (the lock is red): the built-in category's level when the app knows
     * it (a server can't soften it), else the server's; a category nobody describes decrypts (fail closed).
     */
    fun decrypts(category: String): Boolean =
        (builtIn.categories[category] ?: serverList?.categories?.get(category))?.decrypts ?: true

    /** The level a warned [category] sets: `middleman` (amber) or `compromised` (red). */
    fun level(category: String): String = if (decrypts(category)) HostCategory.COMPROMISED else HostCategory.MIDDLEMAN

    /** Whether the built-in or the server's list describes [category]. */
    fun knows(category: String): Boolean = category in builtIn.categories || serverList?.categories?.containsKey(category) == true

    /** Why a category is listed, from the server's list or the built-in one. */
    fun why(category: String): String = serverList?.categories?.get(category)?.why?.takeIf { it.isNotBlank() }
        ?: builtIn.categories[category]?.why.orEmpty()

    /** The signed-in server's list (null: signed out, built-in only). It can only add: built-ins always stay. */
    fun setServer(list: BlockedHosts?) {
        serverMap = list?.hosts.orEmpty().mapNotNull { h ->
            val host = normalize(h.host) ?: return@mapNotNull null
            val action = h.action ?: list?.categories?.get(h.category)?.action ?: builtIn.categories[h.category]?.action ?: BlockedHost.REFUSE
            host to h.copy(host = host, action = action)
        }.toMap()
        serverList = list
    }

    /**
     * The entry [host] falls under (it or a parent domain), or null when it isn't listed. The most specific entry
     * wins (§5.4); for the same name, refuse beats warn. A server can only add, never soften: an entry only the
     * server's list has that would merely warn under a refused built-in parent leaves the built-in refusal in force.
     */
    fun match(host: String): BlockedHost? {
        val h = normalize(host) ?: return null
        val candidates = if (isIpLiteral(h)) listOf(h) else generateSequence(h) { d -> d.indexOf('.').takeIf { it >= 0 }?.let { d.substring(it + 1) } }.toList()
        candidates.forEachIndexed { i, d ->
            val b = builtIn.hosts[d]
            val sv = serverMap[d]
            val pick = listOfNotNull(b, sv).let { here -> here.firstOrNull { it.refuse } ?: here.firstOrNull() } ?: return@forEachIndexed
            if (!pick.refuse && b == null) {
                candidates.drop(i + 1).firstNotNullOfOrNull { builtIn.hosts[it]?.takeIf { e -> e.refuse } }?.let { return it }
            }
            return pick
        }
        return null
    }

    /** The entry for [url]'s host, or null when it isn't listed (or isn't a URL). */
    fun matchUrl(url: String): BlockedHost? = Urls.parse(url)?.host?.takeIf { it.isNotEmpty() }?.let(::match)

    /** The refusing entry for [host], or null when it isn't refused (unlisted, or only warned about). */
    fun refusing(host: String): BlockedHost? = match(host)?.takeIf { it.refuse }

    /** The warning entry for [host], or null when it isn't listed or is refused outright. */
    fun warning(host: String): BlockedHost? = match(host)?.takeIf { !it.refuse }

    companion object {
        /** The app's list: the built-in one plus the signed-in server's. */
        val app = ThirdPartyList(::builtInThirdPartyJson)

        /**
         * A host as written anywhere (`Push.Apple.com.`, `api.push.apple.com:443`, `[2001:db8::1]:8443`, a URL) reduced
         * to how the list writes it: lowercase, no port, no brackets, no trailing dot. Null when nothing is left.
         */
        fun normalize(host: String): String? {
            var h = host.trim().lowercase()
            if (h.contains("://")) h = Urls.parse(h)?.host ?: return null
            if (h.startsWith("[")) {
                h = h.substring(1).substringBefore(']')
            } else if (h.count { it == ':' } == 1) {
                h = h.substringBefore(':')
            }
            h = h.trimEnd('.')
            return h.ifEmpty { null }
        }

        private fun isIpLiteral(h: String): Boolean = ':' in h || h.all { it.isDigit() || it == '.' }

        /**
         * Reads spec/third-party-hosts.json: `{version, categories: {name: {action, why}}, hosts: {category: [host…]}}`.
         * A category written the old way (a bare description) or without an action refuses.
         */
        private fun parseSpec(json: String): Parsed {
            val root = Hfcp.json.parseToJsonElement(json).jsonObject
            val version = root["version"]?.jsonPrimitive?.content.orEmpty()
            val categories = (root["categories"] as? JsonObject).orEmpty().mapValues { (_, v) ->
                when (v) {
                    is JsonObject -> HostCategory(
                        action = (v["action"] as? JsonPrimitive)?.content ?: BlockedHost.REFUSE,
                        why = (v["why"] as? JsonPrimitive)?.content.orEmpty(),
                        level = (v["level"] as? JsonPrimitive)?.content,
                    )
                    is JsonPrimitive -> HostCategory(BlockedHost.REFUSE, v.content)
                    else -> HostCategory()
                }
            }
            val hosts = (root["hosts"] as? JsonObject).orEmpty().flatMap { (category, list) ->
                val action = categories[category]?.action ?: BlockedHost.REFUSE
                (list as? JsonArray).orEmpty().mapNotNull { e ->
                    normalize(e.jsonPrimitive.content)?.let { it to BlockedHost(it, category, action = action) }
                }
            }.toMap()
            return Parsed(version, categories, hosts)
        }
    }
}

/**
 * Who is in the path of a server the person uses, beyond the server itself (§5.4 warn tier): the typed address or
 * the API on a tunnel or cloud host, the media server on one, and what the server reports in discovery (a proxy in
 * front of it). Each is shown once at sign-in and stays reachable from the app.
 */
object ThirdPartyWarnings {
    /**
     * Every warning that applies: the app's own checks of the server's address, its API and its media servers
     * ([mediaUrls] and discovery's `calls.media_url`) against the list, then the server's own discovery `warnings`
     * (a proxy in front of it, push). One per (about, host): the server reports some of what the app finds itself.
     */
    fun of(
        origin: String?,
        api: String?,
        discovery: Discovery?,
        mediaUrls: Collection<String> = emptyList(),
        list: ThirdPartyList = ThirdPartyList.app,
    ): List<ThirdPartyWarning> {
        val out = mutableListOf<ThirdPartyWarning>()
        fun add(about: String, address: String?) {
            val h = address?.let(ThirdPartyList::normalize) ?: return
            val w = list.warning(h) ?: return
            out += ThirdPartyWarning(
                about = about, host = h, listed = w.host, provider = Providers.name(w.host), category = w.category,
                level = list.level(w.category), why = list.why(w.category),
            )
        }
        add("server", origin)
        add("server", api)
        (mediaUrls + listOfNotNull(discovery?.calls?.mediaUrl)).forEach { add("media", it) }
        discovery?.thirdParty?.warnings.orEmpty().forEach { w ->
            // The worse of the server's level and the category's (a proxy rewriting discovery can't soften one the app
            // knows); an older server sends none, and a proxy it detected always terminated TLS.
            val said = w.level?.takeIf { it == HostCategory.MIDDLEMAN || it == HostCategory.COMPROMISED }
                ?: HostCategory.COMPROMISED.takeIf { w.about == "proxy" }
            val known = list.knows(w.category)
            val red = said == HostCategory.COMPROMISED || (known && list.decrypts(w.category)) || (said == null && !known)
            out += w.copy(
                host = w.host?.let(ThirdPartyList::normalize),
                provider = Providers.name(w.provider ?: w.listed ?: w.host),
                level = if (red) HostCategory.COMPROMISED else HostCategory.MIDDLEMAN,
                why = w.why.ifBlank { list.why(w.category) },
            )
        }
        return out.distinctBy { it.about to (it.host ?: it.provider) }
    }

    /**
     * The warning for a local address on a company's VPN (§4.1 `via`): amber for Tailscale and the like. Null for the
     * LAN and a VPN of one's own. An entry the app doesn't know is still a third party.
     *
     * The address itself counts too, whatever the server said: a name on the list, or ([unknown]) one in the range
     * Tailscale shares with others when nobody can tell whose it is.
     */
    fun via(host: String?, at: String, list: ThirdPartyList = ThirdPartyList.app, unknown: Boolean = false): ThirdPartyWarning? {
        val named = ThirdPartyList.normalize(at)?.let(list::warning)
        if (named != null && named.host != host) return via(named.host, at, list)
        if (host.isNullOrBlank()) {
            return if (!unknown) null else ThirdPartyWarning(
                about = "server", host = at, provider = UNKNOWN_PROVIDER, level = HostCategory.MIDDLEMAN, why = UNKNOWN_VPN,
            )
        }
        val e = list.warning(host)
        val category = e?.category.orEmpty()
        return ThirdPartyWarning(
            about = "server", host = at, listed = host, provider = Providers.name(host), category = category,
            level = if (e == null) HostCategory.MIDDLEMAN else list.level(category), why = list.why(category),
        )
    }

    private const val UNKNOWN_PROVIDER = "an unknown VPN"

    /** Whether [provider] stands for a VPN nobody can name ([via]). */
    fun isUnknownVpn(provider: String?): Boolean = provider == UNKNOWN_PROVIDER

    private const val UNKNOWN_VPN = "This address is in a range that VPN companies such as Tailscale use, and your server can't tell whose VPN it is. " +
        "A company's VPN sees who connects and when. If your household runs the VPN itself, whoever runs the server can say so (HOMEWREN_LOCAL_VPN=own)."

    /** One short line about a warning: "Through Tailscale · laptop.tail1234.ts.net", "Calls through AWS · …". */
    fun line(w: ThirdPartyWarning): String {
        val through = when {
            w.decrypts && w.about == "media" -> "Calls readable by"
            w.decrypts && w.about == "push" -> "Notifications readable by"
            w.decrypts -> "Readable by"
            w.about == "media" -> "Calls through"
            w.about == "push" -> "Notifications through"
            else -> "Through"
        }
        val provider = w.provider ?: w.listed ?: w.host ?: "a third party"
        val where = w.host?.takeIf { it != provider }?.let { " · $it" }.orEmpty()
        return "$through $provider$where"
    }
}

/** Plain names for who runs a listed host: `ts.net` is Tailscale, `amazonaws.com` is AWS. */
object Providers {
    private val byDomain = listOf(
        "ts.net" to "Tailscale", "tailscale.com" to "Tailscale", "tailscale.io" to "Tailscale",
        "trycloudflare.com" to "Cloudflare", "cloudflare.com" to "Cloudflare", "cloudflare.net" to "Cloudflare",
        "cloudflareaccess.com" to "Cloudflare", "workers.dev" to "Cloudflare", "pages.dev" to "Cloudflare",
        "ngrok.io" to "ngrok", "ngrok.app" to "ngrok", "ngrok-free.app" to "ngrok", "ngrok.com" to "ngrok",
        "zerotier.com" to "ZeroTier", "twingate.com" to "Twingate", "netbird.io" to "NetBird", "husarnet.com" to "Husarnet",
        "cfargotunnel.com" to "Cloudflare", "ngrok-free.dev" to "ngrok", "ngrok.dev" to "ngrok", "ngrok.pizza" to "ngrok",
        "loca.lt" to "localtunnel", "localtunnel.me" to "localtunnel", "serveo.net" to "Serveo", "pinggy.io" to "Pinggy",
        "serveousercontent.com" to "Serveo", "pinggy.link" to "Pinggy", "pinggy.online" to "Pinggy",
        "lhr.life" to "localhost.run", "localhost.run" to "localhost.run", "bore.pub" to "bore",
        "azurefd.net" to "Microsoft Azure Front Door", "edgesuite.net" to "Akamai", "fastlylb.net" to "Fastly",
        "playit.gg" to "playit.gg", "logmein.com" to "LogMeIn",
        "amazonaws.com" to "AWS", "cloudfront.net" to "AWS CloudFront",
        "azure.com" to "Microsoft Azure", "azureedge.net" to "Microsoft Azure", "windows.net" to "Microsoft Azure",
        "azurewebsites.net" to "Microsoft Azure",
        "akamai.net" to "Akamai", "akamaihd.net" to "Akamai", "akamaized.net" to "Akamai", "edgekey.net" to "Akamai",
        "linodeobjects.com" to "Akamai (Linode)",
        "fastly.com" to "Fastly", "fastly.net" to "Fastly", "b-cdn.net" to "Bunny CDN",
        "digitaloceanspaces.com" to "DigitalOcean", "backblazeb2.com" to "Backblaze", "wasabisys.com" to "Wasabi",
        "github.io" to "GitHub Pages", "vercel.app" to "Vercel", "netlify.app" to "Netlify", "fly.dev" to "Fly.io",
        "herokuapp.com" to "Heroku", "onrender.com" to "Render", "livekit.cloud" to "LiveKit Cloud",
    )

    /** What the server's proxy-header check calls a provider (spec `proxy_headers` keys). */
    private val byKey = mapOf(
        "cloudflare" to "Cloudflare", "cloudfront" to "AWS CloudFront", "fastly" to "Fastly", "akamai" to "Akamai",
        "azure front door" to "Microsoft Azure Front Door", "google cloud" to "Google Cloud", "heroku" to "Heroku",
        "vercel" to "Vercel", "netlify" to "Netlify", "fly.io" to "Fly.io",
    )

    /** The provider behind [hostOrKey] (a host, a list entry or a proxy-header key); itself when unknown; null for null. */
    fun name(hostOrKey: String?): String? {
        val raw = hostOrKey?.trim()?.takeIf { it.isNotEmpty() } ?: return null
        byKey[raw.lowercase()]?.let { return it }
        val h = ThirdPartyList.normalize(raw) ?: return raw
        return byDomain.firstOrNull { (d, _) -> h == d || h.endsWith(".$d") }?.second ?: raw
    }
}

/** A request to a refused third-party host (spec §5.4): refused before it leaves the phone, like plaintext. */
class ThirdPartyHostException(url: String, val entry: BlockedHost) :
    ForeignHostException(url, "Refused to contact ${redact(url)}: it is a third party (${entry.category}: ${entry.host}).")

/** Whether this failure is a third-party refusal: ours ([ThirdPartyHostException]) or the server's `transport.third_party`. */
val Throwable.isThirdPartyRefusal: Boolean
    get() = this is ThirdPartyHostException || (this is com.amolven.homewren.core.api.HfcpException && code == "transport.third_party")
