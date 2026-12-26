package com.amolven.homewren.core.api

import io.ktor.client.HttpClient
import io.ktor.client.HttpClientConfig
import io.ktor.client.plugins.HttpTimeout
import io.ktor.client.plugins.timeout
import io.ktor.client.plugins.websocket.WebSockets
import io.ktor.client.request.HttpRequestBuilder
import io.ktor.client.request.header
import io.ktor.client.request.parameter
import io.ktor.client.request.request
import io.ktor.client.request.setBody
import io.ktor.client.statement.HttpResponse
import io.ktor.client.statement.bodyAsText
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.content.OutgoingContent
import io.ktor.http.content.TextContent
import io.ktor.http.isSuccess
import io.ktor.utils.io.ByteWriteChannel
import io.ktor.utils.io.writeFully
import com.amolven.homewren.core.devicePlatform
import com.amolven.homewren.core.ioDispatcher
import com.amolven.homewren.core.net.ForeignHostException
import com.amolven.homewren.core.net.HostAllowlist
import com.amolven.homewren.core.net.ThirdPartyList
import com.amolven.homewren.core.net.Urls
import com.amolven.homewren.core.net.redact
import io.ktor.client.plugins.api.createClientPlugin
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import kotlinx.io.IOException
import kotlinx.io.RawSource
import kotlinx.io.buffered

/** The JSON settings every part of the app shares. */
object Hfcp {
    /** Unknown fields are ignored, so a newer server never breaks this app; nulls the app leaves out aren't sent. */
    val json = Json {
        ignoreUnknownKeys = true
        explicitNulls = false
        encodeDefaults = false
        coerceInputValues = true
    }

    /**
     * HFCP's settings for any Ktor client (the app's OkHttp one; tests' mock one). With [allowlist], every request
     * and WebSocket to a host that isn't on it fails with [ForeignHostException] before anything is sent: the
     * engine-independent half of the rule (Android's OkHttp client checks again, for images too).
     */
    fun HttpClientConfig<*>.configure(allowlist: HostAllowlist? = null) {
        expectSuccess = false // HfcpApi turns error answers into HfcpException with the server's code
        followRedirects = false // a redirect would be a request the allowlist check never saw; HFCP servers send none
        if (allowlist != null) {
            install(createClientPlugin("HostAllowlist") {
                onRequest { request, _ -> allowlist.check(request.url.buildString()) }
            })
        }
        install(HttpTimeout) {
            connectTimeoutMillis = 10_000
            requestTimeoutMillis = 30_000
        }
        install(WebSockets)
    }
}

/** A file to upload: [open] is called once per attempt, so a retried upload reads it again from the start. */
interface Upload {
    val name: String?
    val mime: String
    /** Bytes, or -1 when unknown. */
    val size: Long
    /** The bytes (on Android, `contentResolver.openInputStream(uri).asSource()`). May block; it's called off the main thread. */
    fun open(): RawSource
}

/**
 * One HFCP server's API (§7) as one signed-in device sees it. [base] is the absolute `api` URL from discovery;
 * [token] is null only while signing in. [onSignedOut] runs whenever an authenticated call answers 401: the
 * session is over (logged out elsewhere, device revoked, password changed, account disabled).
 */
class HfcpApi(
    http: HttpClient,
    base: String,
    val token: String?,
    /** The server refused how this app reaches it (`transport.third_party`, `transport.insecure`): a blocking screen. */
    private val onRefused: (HfcpException) -> Unit = {},
    private val onSignedOut: (HfcpException) -> Unit = {},
) {
    /** Where the server is reached right now: the client that knows how to trust that address, and its API base. */
    data class Endpoint(val http: HttpClient, val base: String)

    /**
     * Changes when the app moves between the server's addresses (§4.1): requests from then on go there. Whoever
     * changes it has checked that the same server answers at the new one.
     */
    @kotlin.concurrent.Volatile var endpoint = Endpoint(http, base)

    val http: HttpClient get() = endpoint.http
    val base: String get() = endpoint.base
    val webSocketUrl: String get() = ServerAddress.webSocketUrl(base)

    // ---- accounts (§5.3) ----

    /** Signs in as a device; [platform] (`mobile`, `desktop`, `web`) is how its presence counts (§6.12). */
    suspend fun login(username: String, password: String, deviceName: String, platform: String? = devicePlatform): LoginResult =
        call(HttpMethod.Post, "/auth/login", buildJsonObject {
            put("username", username); put("password", password); put("device_name", deviceName)
            if (platform != null) put("platform", platform)
        }, LoginResult.serializer())

    suspend fun register(username: String, password: String, displayName: String?): User =
        call(HttpMethod.Post, "/auth/register", buildJsonObject {
            put("username", username); put("password", password)
            if (!displayName.isNullOrBlank()) put("display_name", displayName)
        }, User.serializer())

    suspend fun logout() = exec(HttpMethod.Post, "/auth/logout", null)

    /** The server's third-party list (§5.4; no token needed). */
    suspend fun blockedHosts(): BlockedHosts = call(HttpMethod.Get, "/blocked-hosts", null, BlockedHosts.serializer())

    /** Every address the server can be reached at (§4.1); 404 from a server without local access. */
    suspend fun addresses(): com.amolven.homewren.core.net.AddressList =
        call(HttpMethod.Get, "/addresses", null, com.amolven.homewren.core.net.AddressList.serializer())

    suspend fun me(): User = call(HttpMethod.Get, "/me", null, User.serializer())

    /** Changes the display name and/or the avatar; [avatar] = [JsonNull] removes it, null leaves it alone. */
    suspend fun updateMe(displayName: String? = null, avatar: JsonElement? = null, voicemail: Boolean? = null): User =
        call(HttpMethod.Patch, "/me", JsonObject(buildMap {
            if (displayName != null) put("display_name", JsonPrimitive(displayName))
            if (avatar != null) put("avatar", avatar)
            if (voicemail != null) put("voicemail", JsonPrimitive(voicemail))
        }), User.serializer())

    suspend fun changePassword(old: String, new: String) =
        exec(HttpMethod.Post, "/me/password", buildJsonObject { put("old", old); put("new", new) })

    suspend fun devices(): List<Device> = call(HttpMethod.Get, "/me/devices", null, ListSerializer(Device.serializer()))

    suspend fun revokeDevice(id: String) = exec(HttpMethod.Delete, "/me/devices/${enc(id)}", null)

    // ---- presence (§6.12) ----

    /** Everyone on this server who isn't offline, and you (the shape of `presence.snapshot`). */
    suspend fun presence(): com.amolven.homewren.core.state.PresenceSnapshot =
        call(HttpMethod.Get, "/presence", null, com.amolven.homewren.core.state.PresenceSnapshot.serializer())

    suspend fun myStatus(): com.amolven.homewren.core.state.PresenceInfo =
        call(HttpMethod.Get, "/me/status", null, com.amolven.homewren.core.state.PresenceInfo.serializer())

    /** Sets your status (auto, idle, dnd, invisible) until [until] (RFC 3339; null: until you change it). */
    suspend fun setStatus(status: String, until: String?): com.amolven.homewren.core.state.PresenceInfo =
        call(HttpMethod.Put, "/me/status", buildJsonObject {
            put("status", status)
            if (until != null) put("until", until) else put("until", kotlinx.serialization.json.JsonNull)
        }, com.amolven.homewren.core.state.PresenceInfo.serializer())

    /** Whether my status shows on other servers and networks, and where. */
    suspend fun statusSharing(): com.amolven.homewren.core.state.StatusSharing =
        call(HttpMethod.Get, "/me/status-sharing", null, com.amolven.homewren.core.state.StatusSharing.serializer())

    suspend fun setStatusSharing(enabled: Boolean): com.amolven.homewren.core.state.StatusSharing =
        call(HttpMethod.Put, "/me/status-sharing", buildJsonObject { put("enabled", enabled) }, com.amolven.homewren.core.state.StatusSharing.serializer())

    suspend fun users(query: String): List<User> =
        call(HttpMethod.Get, "/users", null, ListSerializer(User.serializer())) { parameter("q", query) }

    // ---- sync and events (§8) ----

    suspend fun sync(limit: Int = 50): SyncSnapshot =
        call(HttpMethod.Get, "/sync", null, SyncSnapshot.serializer()) { parameter("limit", limit) }

    /** Long-poll: everything after [after], waiting up to [timeoutSeconds] for something to happen. */
    suspend fun events(after: Long, timeoutSeconds: Int = 30): EventPage =
        call(HttpMethod.Get, "/events", null, EventPage.serializer()) {
            parameter("after", after)
            parameter("timeout", timeoutSeconds)
            timeout { requestTimeoutMillis = (timeoutSeconds + 15) * 1000L; socketTimeoutMillis = (timeoutSeconds + 15) * 1000L }
        }

    // ---- conversations (§6.2–6.4) ----

    suspend fun conversations(): List<Conversation> = call(HttpMethod.Get, "/conversations", null, ListSerializer(Conversation.serializer()))

    suspend fun conversation(id: String): Conversation = call(HttpMethod.Get, "/conversations/${enc(id)}", null, Conversation.serializer())

    suspend fun createConversation(type: String, members: List<String>, title: String? = null): Conversation =
        call(HttpMethod.Post, "/conversations", JsonObject(buildMap {
            put("type", JsonPrimitive(type))
            put("members", kotlinx.serialization.json.JsonArray(members.map(::JsonPrimitive)))
            if (!title.isNullOrBlank()) put("title", JsonPrimitive(title))
        }), Conversation.serializer())

    /**
     * Opens a chat on another network through the caller's own bridge for it (§10.5): [target] is `net/text` as
     * typed. The server waits up to 20 s for the bridge, so this waits [Bridges.OPEN_TIMEOUT_MS]. An already-open chat
     * comes back as the same portal.
     */
    suspend fun openBridged(target: String): Conversation =
        call(HttpMethod.Post, "/conversations", buildJsonObject { put("target", target) }, Conversation.serializer()) {
            timeout { requestTimeoutMillis = Bridges.OPEN_TIMEOUT_MS; socketTimeoutMillis = Bridges.OPEN_TIMEOUT_MS }
        }

    /** Renames a group or changes its history setting (an owner only). */
    suspend fun updateConversation(id: String, title: String? = null, history: String? = null): Conversation =
        call(HttpMethod.Patch, "/conversations/${enc(id)}", JsonObject(buildMap {
            if (title != null) put("title", JsonPrimitive(title))
            if (history != null) put("history", JsonPrimitive(history))
        }), Conversation.serializer())

    suspend fun addMember(id: String, addr: String): Conversation =
        call(HttpMethod.Post, "/conversations/${enc(id)}/members", buildJsonObject { put("addr", addr) }, Conversation.serializer())

    /** The conversation as it is now, or null when you removed yourself (the server answers 204). */
    suspend fun removeMember(id: String, addr: String): Conversation? =
        callNullable(HttpMethod.Delete, "/conversations/${enc(id)}/members/${enc(addr)}", null, Conversation.serializer())

    // ---- messages (§6.5) ----

    /** Sends; a retry with the same [txn] returns the original message (§7, idempotent sends). */
    suspend fun send(conv: String, payload: JsonObject): Message =
        call(HttpMethod.Post, "/conversations/${enc(conv)}/messages", payload, Message.serializer())

    suspend fun history(conv: String, before: Long? = null, limit: Int = 50): MessagePage =
        call(HttpMethod.Get, "/conversations/${enc(conv)}/messages", null, MessagePage.serializer()) {
            if (before != null) parameter("before", before)
            parameter("limit", limit)
        }

    suspend fun markRead(conv: String, n: Long) =
        exec(HttpMethod.Post, "/conversations/${enc(conv)}/read", buildJsonObject { put("n", n) })

    suspend fun message(id: String): Message = call(HttpMethod.Get, "/messages/${enc(id)}", null, Message.serializer())

    suspend fun edit(id: String, body: Body): Message =
        call(HttpMethod.Patch, "/messages/${enc(id)}", buildJsonObject { put("body", Hfcp.json.encodeToJsonElement(Body.serializer(), body)) }, Message.serializer())

    suspend fun delete(id: String): Message = call(HttpMethod.Delete, "/messages/${enc(id)}", null, Message.serializer())

    suspend fun react(id: String, key: String, add: Boolean) =
        exec(if (add) HttpMethod.Put else HttpMethod.Delete, "/messages/${enc(id)}/reactions/${enc(key)}", null)

    suspend fun search(query: String, conv: String? = null, limit: Int = 20): SearchResult =
        call(HttpMethod.Get, "/search", null, SearchResult.serializer()) {
            parameter("q", query)
            if (conv != null) parameter("conv", conv)
            parameter("limit", limit)
        }

    // ---- cards, pins and send later (§6.5, §6.14, §7.1) ----

    /** Changes a card: `POST /messages/{id}/{path}`; the answer is the message as it is now. */
    suspend fun changeCard(id: String, path: String, body: JsonObject): Message =
        call(HttpMethod.Post, "/messages/${enc(id)}/$path", body, Message.serializer())

    /** The commands of the bots in a conversation (§11.5). */
    suspend fun commands(conv: String): List<BotCommand> = call(HttpMethod.Get, "/conversations/${enc(conv)}/commands", null, ListSerializer(BotCommand.serializer()))

    /** Runs a bot's command; the answer comes as a message. Returns the interaction's id. */
    suspend fun runCommand(conv: String, txn: String, c: BotCommand, options: JsonObject): String =
        call(HttpMethod.Post, "/conversations/${enc(conv)}/commands", buildJsonObject {
            put("txn", txn); put("bot", c.bot); put("name", c.name); put("options", options)
        }, InteractionStarted.serializer()).id

    /** Presses a button under a bot's message (§11.6). */
    suspend fun pressButton(message: String, action: String): String =
        call(HttpMethod.Post, "/messages/${enc(message)}/actions/${enc(action)}", null, InteractionStarted.serializer()).id

    /** Pins a message for everyone in its conversation, or unpins it. */
    suspend fun pin(id: String, on: Boolean) = exec(if (on) HttpMethod.Put else HttpMethod.Delete, "/messages/${enc(id)}/pin", null)

    suspend fun pins(conv: String): List<Message> = call(HttpMethod.Get, "/conversations/${enc(conv)}/pins", null, SearchResult.serializer()).messages

    /** Leaves a message with my server, to send at [payload]'s `at`; a retry with the same `txn` is the same one. */
    suspend fun sendLater(conv: String, payload: JsonObject): Later =
        call(HttpMethod.Post, "/conversations/${enc(conv)}/later", payload, Later.serializer())

    suspend fun later(): List<Later> = call(HttpMethod.Get, "/me/later", null, LaterList.serializer()).later

    /** A time that has passed sends it now. */
    suspend fun changeLater(id: String, at: String? = null, body: Body? = null): Later =
        call(HttpMethod.Patch, "/later/${enc(id)}", JsonObject(buildMap {
            if (at != null) put("at", JsonPrimitive(at))
            if (body != null) put("body", Hfcp.json.encodeToJsonElement(Body.serializer(), body))
        }), Later.serializer())

    suspend fun cancelLater(id: String) = exec(HttpMethod.Delete, "/later/${enc(id)}", null)

    // ---- children's accounts (§6.13) ----

    /** The children I look after; every child for an admin. */
    suspend fun children(): List<Child> = call(HttpMethod.Get, "/children", null, ListSerializer(Child.serializer()))

    suspend fun approvals(): List<Approval> = call(HttpMethod.Get, "/approvals", null, ListSerializer(Approval.serializer()))

    /** [decision]: `approve`, `later` or `block`. */
    suspend fun decide(a: Approval, decision: String) = exec(HttpMethod.Post, "/approvals", JsonObject(buildMap {
        put("child", JsonPrimitive(a.child.addr))
        if (a.conv != null) put("conv", JsonPrimitive(a.conv)) else a.people.firstOrNull()?.let { put("addr", JsonPrimitive(it.addr)) }
        if (a.trust) put("kind", JsonPrimitive(a.kind))
        put("decision", JsonPrimitive(decision))
    }))

    /** Admin: makes [addr] a child's account, or changes its stage and guardians. */
    suspend fun markChild(addr: String, stage: String, guardians: List<String>, timeZone: String) =
        exec(HttpMethod.Put, "/children/${enc(addr)}", buildJsonObject {
            put("stage", stage)
            put("guardians", kotlinx.serialization.json.JsonArray(guardians.map(::JsonPrimitive)))
            put("time_zone", timeZone)
        })

    /** Changes a child's rules; only the fields in [changes]. */
    suspend fun updateChild(addr: String, changes: JsonObject) = exec(HttpMethod.Patch, "/children/${enc(addr)}", changes)

    /** An ordinary account again. */
    suspend fun unmarkChild(addr: String) = exec(HttpMethod.Delete, "/children/${enc(addr)}", null)

    /** Decides about [person] for a child; null fields stay as they are. */
    suspend fun setChildPerson(child: String, person: String, state: String, always: Boolean? = null, trusted: Boolean? = null) =
        exec(HttpMethod.Put, "/children/${enc(child)}/people", JsonObject(buildMap {
            put("addr", JsonPrimitive(person))
            put("state", JsonPrimitive(state))
            if (always != null) put("always", JsonPrimitive(always))
            if (trusted != null) put("trusted", JsonPrimitive(trusted))
        }))

    /** They are new again. */
    suspend fun forgetChildPerson(child: String, person: String) =
        exec(HttpMethod.Delete, "/children/${enc(child)}/people", buildJsonObject { put("addr", person) })

    /** Takes a trusted adult away; the child is told who did it. */
    suspend fun removeTrusted(child: String, person: String) =
        exec(HttpMethod.Delete, "/children/${enc(child)}/trusted", buildJsonObject { put("addr", person) })

    /** My own rules, on a child's account; `not_found` on any other. */
    suspend fun myChild(): Child = call(HttpMethod.Get, "/me/child", null, Child.serializer())

    /** Asks my guardians for someone I can always reach, or lets one go. */
    suspend fun askTrusted(addr: String) = exec(HttpMethod.Post, "/me/child/trusted", buildJsonObject { put("addr", addr) })
    suspend fun dropTrusted(addr: String) = exec(HttpMethod.Delete, "/me/child/trusted", buildJsonObject { put("addr", addr) })

    // ---- reach, contact rules and requests (§6.10) ----

    /** How [addr] can be reached: HFCP first, then other networks, each available or with the reason it isn't. */
    suspend fun lookup(addr: String): LookupResult =
        call(HttpMethod.Get, "/lookup", null, LookupResult.serializer()) { parameter("addr", addr) }

    suspend fun contactRules(): ContactRules = call(HttpMethod.Get, "/me/contact-rules", null, ContactRules.serializer())

    /** Changes one network's rules; null fields stay as they are. */
    suspend fun updateContactRules(network: String, strangers: String? = null, contacts: Boolean? = null, paired: Boolean? = null): ContactRules =
        call(HttpMethod.Patch, "/me/contact-rules", buildJsonObject {
            put("networks", buildJsonObject {
                put(network, JsonObject(buildMap {
                    if (strangers != null) put("strangers", JsonPrimitive(strangers))
                    if (contacts != null) put("contacts", JsonPrimitive(contacts))
                    if (paired != null) put("paired", JsonPrimitive(paired))
                }))
            })
        }, ContactRules.serializer())

    /** Always let [match] (an address or a domain) reach you on [network]. */
    suspend fun allowContact(network: String, match: String) =
        exec(HttpMethod.Put, "/me/contact-rules/allow", buildJsonObject { put("network", network); put("match", match) })

    suspend fun disallowContact(network: String, match: String) =
        exec(HttpMethod.Delete, "/me/contact-rules/allow", buildJsonObject { put("network", network); put("match", match) })

    suspend fun requests(): List<RequestInfo> = call(HttpMethod.Get, "/requests", null, ListSerializer(RequestInfo.serializer()))

    /** Accepts a request; [allow] `addr` or `domain` also lets the sender (or their domain) in from now on. */
    suspend fun acceptRequest(conv: String, allow: String? = null): Conversation =
        call(HttpMethod.Post, "/requests/${enc(conv)}/accept", if (allow != null) buildJsonObject { put("allow", allow) } else null, Conversation.serializer())

    suspend fun declineRequest(conv: String) = exec(HttpMethod.Post, "/requests/${enc(conv)}/decline", null)

    // ---- my bridges (§10.1) ----

    suspend fun myBridges(): List<Bridge> = call(HttpMethod.Get, "/me/bridges", null, ListSerializer(Bridge.serializer()))

    /** Sets up a bridge for me; the answer's token (or a component's secret) is shown once. */
    suspend fun createBridge(net: String, name: String, federated: Boolean, reaches: List<String>, about: String? = null): NewBridge =
        call(HttpMethod.Post, "/me/bridges", JsonObject(buildMap {
            put("net", JsonPrimitive(net))
            put("name", JsonPrimitive(name))
            put("federated", JsonPrimitive(federated))
            put("reaches", kotlinx.serialization.json.JsonArray(reaches.map(::JsonPrimitive)))
            if (!about.isNullOrBlank()) put("about", JsonPrimitive(about))
        }), NewBridge.serializer())

    /** Changes a bridge of mine; null fields stay as they are. `disabled` pauses it. */
    suspend fun updateBridge(id: String, name: String? = null, reaches: List<String>? = null, disabled: Boolean? = null): Bridge =
        call(HttpMethod.Patch, "/me/bridges/${enc(id)}", JsonObject(buildMap {
            if (name != null) put("name", JsonPrimitive(name))
            if (reaches != null) put("reaches", kotlinx.serialization.json.JsonArray(reaches.map(::JsonPrimitive)))
            if (disabled != null) put("disabled", JsonPrimitive(disabled))
        }), Bridge.serializer())

    /** A new token; the old one stops working at once. */
    suspend fun rotateBridgeToken(id: String): NewBridge = call(HttpMethod.Post, "/me/bridges/${enc(id)}/token", null, NewBridge.serializer())

    suspend fun deleteBridge(id: String) = exec(HttpMethod.Delete, "/me/bridges/${enc(id)}", null)

    // ---- built-in bridges (§10.10) ----

    /** The networks this server bridges itself, whether I may use each, and my bridge there. */
    suspend fun builtinBridges(): List<BuiltinOffer> = call(HttpMethod.Get, "/me/bridges/builtin", null, ListSerializer(BuiltinOffer.serializer()))

    /** Sets up my built-in bridge for [net] with my [account] there (no token: the server keeps it). */
    suspend fun createBuiltinBridge(net: String, account: String, homeserver: String? = null): BuiltinAnswer =
        call(HttpMethod.Post, "/me/bridges", buildJsonObject {
            put("builtin", net)
            put("account", account)
            if (!homeserver.isNullOrBlank()) put("homeserver", homeserver.trim())
        }, BuiltinAnswer.serializer())

    /**
     * Logs my built-in bridge in as a new device. [password] goes in this one request and is kept nowhere; a wrong one
     * is `bridge.login`. Without [recovery] the answer's `warning` says the device is unverified.
     */
    suspend fun loginBridge(id: String, password: String, homeserver: String? = null, recovery: String? = null): BuiltinAnswer =
        call(HttpMethod.Post, "/me/bridges/${enc(id)}/login", buildJsonObject {
            put("password", password)
            if (!homeserver.isNullOrBlank()) put("homeserver", homeserver.trim())
            if (!recovery.isNullOrBlank()) put("recovery", recovery.trim())
        }, BuiltinAnswer.serializer()) {
            // The server waits for the network's login (up to a few minutes with key backup).
            timeout { requestTimeoutMillis = 200_000; socketTimeoutMillis = 200_000 }
        }

    /** Signs my built-in bridge's device out and forgets its keys; its chats stay. */
    suspend fun logoutBridge(id: String): BuiltinAnswer = call(HttpMethod.Post, "/me/bridges/${enc(id)}/logout", null, BuiltinAnswer.serializer())

    /** Admin: every built-in network, who may use it, its worker and catch-up limits. */
    suspend fun adminBuiltin(): List<BuiltinAdmin> = call(HttpMethod.Get, "/admin/bridges/builtin", null, ListSerializer(BuiltinAdmin.serializer()))

    /** Admin: changes a built-in network; null fields stay as they are. */
    suspend fun updateAdminBuiltin(
        net: String,
        mode: String? = null,
        people: List<String>? = null,
        catchupMaxAge: Int? = null,
        catchupMaxEvents: Int? = null,
    ): BuiltinAdmin = call(HttpMethod.Patch, "/admin/bridges/builtin/${enc(net)}", builtinPatch(mode, people, catchupMaxAge, catchupMaxEvents), BuiltinAdmin.serializer())

    /** Admin: restarts a paused or stuck worker. */
    suspend fun restartBuiltin(net: String): BuiltinAdmin = call(HttpMethod.Post, "/admin/bridges/builtin/${enc(net)}/restart", null, BuiltinAdmin.serializer())

    // ---- administration (§6.8) ----

    /** Every bridge on the server (Admin › Bridges). */
    suspend fun adminBridges(): List<Bridge> = call(HttpMethod.Get, "/admin/bridges", null, ListSerializer(Bridge.serializer()))

    suspend fun adminUsers(): List<AdminUser> = call(HttpMethod.Get, "/admin/users", null, ListSerializer(AdminUser.serializer()))

    /** Sets an account's reach; lowering it makes the account leave chats outside it ([AdminUser.left]). */
    suspend fun setReach(addr: String, reach: String): AdminUser =
        call(HttpMethod.Patch, "/admin/users/${enc(addr)}", buildJsonObject { put("reach", reach) }, AdminUser.serializer())

    /** Sets what an account may do (§6.15), all of it at once, and its reach when given (a child's guardians set that). */
    suspend fun setLimits(addr: String, reach: String?, limits: AccountLimits): AdminUser =
        call(HttpMethod.Patch, "/admin/users/${enc(addr)}", JsonObject(buildMap {
            if (reach != null) put("reach", JsonPrimitive(reach))
            put("limits", limits.json())
        }), AdminUser.serializer())

    suspend fun adminSettings(): AdminSettings = call(HttpMethod.Get, "/admin/settings", null, AdminSettings.serializer())

    /** What new accounts start with. */
    suspend fun setNewAccounts(start: NewAccounts): AdminSettings =
        call(HttpMethod.Patch, "/admin/settings", buildJsonObject {
            put("new_accounts", buildJsonObject { put("reach", start.reach); put("limits", start.limits.json()) })
        }, AdminSettings.serializer())

    // ---- calls (§6.9, Calls profile) ----

    /**
     * Starts a call in [conv], or joins the one in progress there (its kind wins). [line]: which of my lines a call
     * through a bridge uses (§10.11); without one the server takes the chat's last.
     */
    suspend fun startCall(conv: String, kind: String, line: String? = null): CallJoin =
        call(HttpMethod.Post, "/conversations/${enc(conv)}/call", buildJsonObject {
            put("kind", kind)
            if (line != null) put("line", line)
        }, CallJoin.serializer())

    // ---- calls through a bridge (§10.11) ----

    /** The lines I may call from. An older server has none. */
    suspend fun myLines(): List<Line> = call(HttpMethod.Get, "/me/lines", null, ListSerializer(Line.serializer()))

    /** Passes a call on: `now`, or `ask` first with the caller on hold. */
    suspend fun transferCall(id: String, to: String, mode: String): Call =
        call(HttpMethod.Post, "/calls/${enc(id)}/transfer", buildJsonObject { put("to", to); put("mode", mode) }, Call.serializer())

    suspend fun completeTransfer(id: String) = exec(HttpMethod.Post, "/calls/${enc(id)}/transfer/complete", null)

    /** Takes the caller back. */
    suspend fun cancelTransfer(id: String) = exec(HttpMethod.Delete, "/calls/${enc(id)}/transfer", null)

    /** Who used my line and how much, without the numbers. */
    suspend fun bridgeUsage(id: String, days: Int = 30, admin: Boolean = false): List<LineUse> =
        call(HttpMethod.Get, "/${if (admin) "admin" else "me"}/bridges/${enc(id)}/usage?days=$days", null, ListSerializer(LineUse.serializer()))

    /** My own use of the lines I'm allowed on. */
    suspend fun myUsage(days: Int = 30): List<LineUse> = call(HttpMethod.Get, "/me/lines/usage?days=$days", null, ListSerializer(LineUse.serializer()))

    /** Admin: whether a bridge may carry calls. */
    suspend fun allowCalls(id: String, on: Boolean): Bridge =
        call(HttpMethod.Patch, "/admin/bridges/${enc(id)}", buildJsonObject { put("allow_calls", on) }, Bridge.serializer())

    /** Admin: lets [addr] make calls from a line, with an optional daily limit. */
    suspend fun allowOnLine(bridge: String, line: String, addr: String, minutesPerDay: Int?) =
        exec(HttpMethod.Put, "/admin/bridges/${enc(bridge)}/lines/${enc(line)}/people/${enc(addr)}", buildJsonObject { if (minutesPerDay != null) put("minutes_per_day", minutesPerDay) })

    /** The line's owner, or an admin, stops someone calling from it. */
    suspend fun removeFromLine(bridge: String, line: String, addr: String, admin: Boolean) =
        exec(HttpMethod.Delete, "/${if (admin) "admin" else "me"}/bridges/${enc(bridge)}/lines/${enc(line)}/people/${enc(addr)}", null)

    /** The call in progress in [conv], or null when there is none (`200 null`). */
    suspend fun currentCall(conv: String): Call? =
        callNullable(HttpMethod.Get, "/conversations/${enc(conv)}/call", null, Call.serializer())

    /** Answer, rejoin, or join from another device. */
    suspend fun joinCall(id: String): CallJoin = call(HttpMethod.Post, "/calls/${enc(id)}/join", null, CallJoin.serializer())

    /** Records the call; returns once everyone in it was told (§6.9). */
    suspend fun startRecording(id: String) = exec(HttpMethod.Post, "/calls/${enc(id)}/recording", null)

    suspend fun stopRecording(id: String) = exec(HttpMethod.Delete, "/calls/${enc(id)}/recording", null)

    suspend fun declineCall(id: String) = exec(HttpMethod.Post, "/calls/${enc(id)}/decline", null)

    /** A hint that this device hung up; the media server's report is what counts. */
    suspend fun leaveCall(id: String) = exec(HttpMethod.Post, "/calls/${enc(id)}/leave", null)

    /** Ends it for everyone: the caller, or an owner of a group. */
    suspend fun endCall(id: String) = exec(HttpMethod.Post, "/calls/${enc(id)}/end", null)

    // ---- media (§6.6) ----

    /** Streams [upload] to `POST /media`; the answer is the stored file (`sha256:` id, type, size, dimensions). */
    suspend fun upload(upload: Upload): FileRef =
        call(HttpMethod.Post, "/media", null, FileRef.serializer()) {
            timeout { requestTimeoutMillis = Long.MAX_VALUE; socketTimeoutMillis = 60_000L } // a video over a slow line takes as long as it takes, while bytes go out
            setBody(object : OutgoingContent.WriteChannelContent() {
                override val contentType: ContentType = runCatching { ContentType.parse(upload.mime) }.getOrDefault(ContentType.Application.OctetStream)
                override val contentLength: Long? = upload.size.takeIf { it >= 0 }
                override suspend fun writeTo(channel: ByteWriteChannel) {
                    val buffer = ByteArray(64 * 1024)
                    val input = withContext(ioDispatcher) { upload.open().buffered() }
                    input.use {
                        while (true) {
                            val n = withContext(ioDispatcher) { it.readAtMostTo(buffer, 0, buffer.size) }
                            if (n < 0) break
                            channel.writeFully(buffer, 0, n)
                        }
                    }
                }
            })
        }

    // ---- plumbing ----

    private suspend fun <T> call(
        method: HttpMethod,
        path: String,
        body: JsonElement?,
        serializer: KSerializer<T>,
        configure: HttpRequestBuilder.() -> Unit = {},
    ): T {
        val response = execute(method, path, body, configure)
        return Hfcp.json.decodeFromString(serializer, response.bodyAsText())
    }

    /** A call whose answer has no body worth reading (`204`). */
    private suspend fun exec(method: HttpMethod, path: String, body: JsonElement?) {
        execute(method, path, body) {}
    }

    private suspend fun <T> callNullable(method: HttpMethod, path: String, body: JsonElement?, serializer: KSerializer<T>): T? {
        val response = execute(method, path, body) {}
        val text = response.bodyAsText()
        if (response.status.value == 204 || text.isBlank() || text.trim() == "null") return null
        return Hfcp.json.decodeFromString(serializer, text)
    }

    private suspend fun execute(method: HttpMethod, path: String, body: JsonElement?, configure: HttpRequestBuilder.() -> Unit): HttpResponse {
        val at = endpoint
        val response = try {
            at.http.request(at.base + path) {
                this.method = method
                token?.let { header(HttpHeaders.Authorization, "Bearer $it") }
                if (body != null) setBody(TextContent(Hfcp.json.encodeToString(JsonElement.serializer(), body), ContentType.Application.Json))
                configure()
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: ForeignHostException) {
            throw e
        } catch (e: IOException) { // Ktor's timeouts are IOExceptions too
            throw HfcpNetworkException("Can't reach the server.", e)
        }
        if (!response.status.isSuccess()) {
            val error = failure(response)
            if (error.signedOut && token != null) onSignedOut(error)
            if (error.code == "transport.third_party" || error.code == "transport.insecure") onRefused(error)
            throw error
        }
        return response
    }

    companion object {
        /** One path segment: an address's `/`, `:`, `@`, `+` and `*` percent-encoded too (§3.2). */
        fun enc(part: String): String = Bridges.addrSegment(part)

        /** `PATCH /admin/bridges/builtin/{net}`'s body: only the fields given. */
        fun builtinPatch(mode: String? = null, people: List<String>? = null, catchupMaxAge: Int? = null, catchupMaxEvents: Int? = null): JsonObject =
            JsonObject(buildMap {
                if (mode != null) put("mode", JsonPrimitive(mode))
                if (people != null) put("people", kotlinx.serialization.json.JsonArray(people.map(::JsonPrimitive)))
                if (catchupMaxAge != null) put("catchup_max_age", JsonPrimitive(catchupMaxAge))
                if (catchupMaxEvents != null) put("catchup_max_events", JsonPrimitive(catchupMaxEvents))
            })

        suspend fun failure(response: HttpResponse): HfcpException {
            val text = runCatching { response.bodyAsText() }.getOrDefault("")
            val error = runCatching { Hfcp.json.parseToJsonElement(text).jsonObject["error"]?.jsonObject }.getOrNull()
            val code = error?.get("code")?.jsonPrimitive?.content ?: "http_${response.status.value}"
            val message = error?.get("message")?.jsonPrimitive?.content ?: "The server answered with an error (${response.status.value})."
            return HfcpException(response.status.value, code, message)
        }

        /**
         * Reads the server's discovery document (§4) and makes its `api` absolute. Refuses an https server whose
         * document points at an unencrypted API: that would be a silent downgrade.
         */
        suspend fun discover(http: HttpClient, server: ServerAddress, refused: ThirdPartyList = ThirdPartyList.app): Discovery {
            // §5.4: a server on a listed host is refused before any request, like plaintext.
            refused.refusing(server.host)?.let { throw thirdParty(server.host, it) }
            val response = try {
                http.request(server.discoveryUrl) { method = HttpMethod.Get }
            } catch (e: CancellationException) {
                throw e
            } catch (e: ForeignHostException) {
                throw e
            } catch (e: IOException) {
                throw HfcpNetworkException("Couldn't reach ${server.host}. Check the address and that the server is running.", e)
            }
            if (!response.status.isSuccess()) {
                throw HfcpException(response.status.value, "discovery", "${server.host} answered ${response.status.value}: is it an HFCP server?")
            }
            val doc = runCatching { Hfcp.json.decodeFromString(Discovery.serializer(), response.bodyAsText()) }.getOrNull()
                ?: throw HfcpException(0, "discovery", "${server.host} isn't an HFCP server (no discovery document).")
            val api = resolveApi(server, doc.api)
            (Urls.parse(api)?.host?.let(refused::refusing))?.let { throw thirdParty(redact(api), it) }
            if (!server.plainHttp && api.startsWith("http://")) {
                throw HfcpException(0, "discovery", "The server's discovery document points at an unencrypted API. Refusing to downgrade.")
            }
            return doc.copy(api = api)
        }

        /** `api` is normally absolute; a relative one is resolved against the server's origin. */
        fun resolveApi(server: ServerAddress, api: String): String {
            val raw = api.ifBlank { "/v1" }
            val absolute = if (Regex("^https?://", RegexOption.IGNORE_CASE).containsMatchIn(raw)) raw
            else server.origin + (if (raw.startsWith("/")) raw else "/$raw")
            return absolute.trimEnd('/')
        }

        /** The refusal of a listed host, in the server's own words and code (§5.4). */
        fun thirdParty(what: String, entry: BlockedHost) = HfcpException(
            403, "transport.third_party",
            "$what is a third party's host (${entry.host}, ${entry.category}). This app only talks to servers you run yourself.",
        )

        /** An API for calls made before there is a session (login, register). */
        fun anonymous(http: HttpClient, base: String) = HfcpApi(http, base, null)
    }
}
