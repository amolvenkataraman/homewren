package com.amolven.homewren.core.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull

// Protocol object shapes (spec/PROTOCOL-v0.1.md §4, §6, §8). Unknown fields are ignored (Hfcp.json), so a newer
// server never breaks this app; every field a server may leave out has a default.

/** `GET /.well-known/hfcp` (§4). [api] is made absolute by [HfcpApi.discover]. */
@Serializable
data class Discovery(
    val hfcp: String,
    val api: String = "",
    val server: ServerInfo? = null,
    val domain: String? = null,
    val registration: String? = null,
    val profiles: List<String> = emptyList(),
    val limits: Limits? = null,
    /** Set by servers started in plaintext test mode (§5.1): the app shows a warning for as long as it sees it. */
    val insecure: Boolean = false,
    /** §5.4: the server refuses third parties, with its list's version and size. */
    @SerialName("third_party") val thirdParty: ThirdPartyInfo? = null,
    /** The Calls profile (`calls`: version 2 is media through the server itself), when calls are on. */
    val calls: CallsInfo? = null,
    /** §2.1: the protocol version and the features this server offers; null on older servers. */
    val version: String? = null,
    val features: List<String>? = null,
) {
    val registrationOpen: Boolean get() = registration == "open"
    fun has(profile: String): Boolean = profile in profiles
}

@Serializable
data class CallsInfo(
    /** 2: media goes through the server itself, negotiated on the WebSocket (§6.9). */
    val v: Int = 1,
    val udp: Int? = null,
    val tcp: Int? = null,
    /** Who may record a call: `anyone` in it, its `starter`, `off`; null on servers without it. */
    val recording: String? = null,
    /** Version 1 only (withdrawn): a separate media server. Never set by a v2 server. */
    @SerialName("media_url") val mediaUrl: String? = null,
)

@Serializable
data class ThirdPartyInfo(
    val refused: Boolean = false,
    @SerialName("list_version") val listVersion: String? = null,
    val hosts: Int? = null,
    /** What the server knows sits in its own path (a proxy in front of it, its media server on a cloud host). */
    val warnings: List<ThirdPartyWarning> = emptyList(),
)

/**
 * A provider in the path that the list says to warn about rather than refuse (§5.4: tunnels, cloud hosting).
 * [about] is `server`, `media`, `push`, `peer` or `proxy`.
 */
@Serializable
data class ThirdPartyWarning(
    val about: String = "server",
    /** The real host (`laptop.tail1234.ts.net`); [listed] is the list entry it falls under (`ts.net`). */
    val host: String? = null,
    val listed: String? = null,
    val provider: String? = null,
    val category: String = "",
    /**
     * The lock it sets: `middleman` (amber: it keeps TLS end to end and sees who connects and when) or `compromised`
     * (red: it terminates TLS and can read every message). Null from older servers: the app works it out.
     */
    val level: String? = null,
    /** For a proxy the server detected: the request headers that showed it (`Cf-Ray`). */
    val detected: List<String> = emptyList(),
    val why: String = "",
) {
    /** It terminates TLS: anything but a clear `middleman` (fail closed). */
    val decrypts: Boolean get() = level != HostCategory.MIDDLEMAN
}

/**
 * One listed host (§5.4): it and every subdomain. [action] is `refuse` or `warn` (null: the category's). [custom]
 * marks the server admin's additions.
 */
@Serializable
data class BlockedHost(val host: String, val category: String = "", val custom: Boolean = false, val action: String? = null) {
    /** Refused like plaintext, rather than only warned about. Anything not clearly `warn` refuses. */
    val refuse: Boolean get() = action != WARN

    companion object {
        const val REFUSE = "refuse"
        const val WARN = "warn"
    }
}

/**
 * What a category means: `refuse` or `warn`, the lock it sets ([level]: `middleman` or `compromised`), and why. An
 * older list's bare description reads as a refusal; a warned category without a level decrypts (fail closed).
 */
@Serializable(with = HostCategorySerializer::class)
data class HostCategory(val action: String = BlockedHost.REFUSE, val why: String = "", val level: String? = null) {
    /** Its providers terminate TLS and can read every message (red), or it is refused. */
    val decrypts: Boolean get() = action != BlockedHost.WARN || level != MIDDLEMAN

    companion object {
        const val MIDDLEMAN = "middleman"
        const val COMPROMISED = "compromised"
    }
}

@Serializable
private data class HostCategoryFields(val action: String = BlockedHost.REFUSE, val why: String = "", val level: String? = null)

internal object HostCategorySerializer : kotlinx.serialization.KSerializer<HostCategory> {
    override val descriptor = HostCategoryFields.serializer().descriptor

    override fun deserialize(decoder: kotlinx.serialization.encoding.Decoder): HostCategory {
        val json = decoder as? kotlinx.serialization.json.JsonDecoder ?: return HostCategoryFields.serializer().deserialize(decoder).let { HostCategory(it.action, it.why, it.level) }
        return when (val e = json.decodeJsonElement()) {
            is kotlinx.serialization.json.JsonPrimitive -> HostCategory(BlockedHost.REFUSE, e.content)
            else -> json.json.decodeFromJsonElement(HostCategoryFields.serializer(), e).let { HostCategory(it.action, it.why, it.level) }
        }
    }

    override fun serialize(encoder: kotlinx.serialization.encoding.Encoder, value: HostCategory) =
        HostCategoryFields.serializer().serialize(encoder, HostCategoryFields(value.action, value.why, value.level))
}

/** `GET /blocked-hosts` (§5.4): the server's list, built-in plus its admin's additions. */
@Serializable
data class BlockedHosts(
    val version: String = "",
    val categories: Map<String, HostCategory> = emptyMap(),
    val hosts: List<BlockedHost> = emptyList(),
)

@Serializable
data class ServerInfo(val name: String = "", val version: String = "")

@Serializable
data class Limits(
    @SerialName("group_size") val groupSize: Int? = null,
    @SerialName("upload_bytes") val uploadBytes: Long? = null,
)

/** A user (§6.1). `GET /me` adds [admin]. [avatarUrl] is a signed thumbnail URL, added wherever a User is returned. */
@Serializable
data class User(
    val id: String = "",
    val addr: String,
    @SerialName("display_name") val displayName: String = "",
    val avatar: String? = null,
    @SerialName("avatar_url") val avatarUrl: String? = null,
    val admin: Boolean = false,
    /** `GET /me` only: how far this account's conversations may reach, set by an admin (§6.10, [Reaches]). */
    val reach: String? = null,
    /** `GET /me` only: people here may leave me a message when I don't answer (§6.9); null from an older server. */
    val voicemail: Boolean? = null,
    /** `GET /me` only: what an admin took away from this account (§6.15). */
    val limits: AccountLimits? = null,
    /** `GET /me` only: a child's account (§6.13). */
    val child: Boolean = false,
    /** `person`, `bot` (§11) or `bridged` (§10). */
    val kind: String = "person",
    /** A bridged person: their network and how they're known there (§10.3). */
    val bridged: BridgedInfo? = null,
)

@Serializable
data class Member(
    val addr: String,
    @SerialName("display_name") val displayName: String = "",
    val role: String = "member",
    @SerialName("read_n") val readN: Long = 0,
    val avatar: String? = null,
    @SerialName("avatar_url") val avatarUrl: String? = null,
    /** `person`, `bot` (§11) or `bridged` (§10). */
    val kind: String = "person",
    /** A bridged person: their network and how they're known there (§10.3). */
    val bridged: BridgedInfo? = null,
    /** The network a remote member is reached through (`hfcp`, `xmpp`, `matrix`, `whatsapp`…); null for local people. */
    val network: String? = null,
    /** A remote member's server: `paired` or `open` (§12.8). */
    val trust: String? = null,
) {
    val owner: Boolean get() = role == "owner"
}

/** A bridged person (`kind: bridged`, §10.3): their network's code and how people there recognise them. */
@Serializable
data class BridgedInfo(val net: String? = null, val remote: String? = null)

/** A bridge a conversation reaches (§10.7). [servers] are the remote servers of a federated network. */
@Serializable
data class ConvBridge(
    val id: String? = null,
    val net: String = "",
    val name: String? = null,
    val federated: Boolean = false,
    val reaches: JsonElement? = null,
    val servers: List<String> = emptyList(),
    /** Whether the portal's remote chat is end-to-end encrypted (null: unsaid, §10.4). */
    val encrypted: Boolean? = null,
)

/** A conversation (§6.2). [lastMessage] and [unread] come only with `GET /conversations` and `GET /sync`. */
@Serializable
data class Conversation(
    val id: String,
    val type: String = "group",
    val title: String? = null,
    val host: String? = null,
    val federation: String = "off",
    val history: String = "joined",
    val members: List<Member> = emptyList(),
    @SerialName("last_n") val lastN: Long = 0,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("last_message") val lastMessage: Message? = null,
    val unread: Int? = null,
    /** `hfcp` or `external` (someone reached through XMPP, Matrix or a bridge); null (older servers) means `hfcp`. */
    val tier: String? = null,
    /** The features every party supports; null (older servers) means all this app knows. Ask [has] (Features.kt). */
    val features: List<String>? = null,
    val bridges: List<ConvBridge> = emptyList(),
    /** The conversation's lock, computed by the server (five levels, net/ConvLock.kt); null on older servers. */
    val security: ConvSecurity? = null,
    /** A chat that carries calls and their log, no messages (§10.11). */
    @SerialName("calls_only") val callsOnly: Boolean = false,
    /** The pinned messages' ids, newest pin first (§6.14). */
    val pins: List<String> = emptyList(),
) {
    val isGroup: Boolean get() = type == "group"
    val isDirect: Boolean get() = type == "direct"
}

/** `security` on a conversation: its level (`local`, `secure`, `platform`, `middleman`, `compromised`) and who is in its path. */
@Serializable
data class ConvSecurity(val level: String? = null, val parties: List<ConvParty> = emptyList())

/** One party in a conversation's path: a paired server, another network's server, a bridge, a tunnel… */
@Serializable
data class ConvParty(
    val kind: String = "",
    val name: String = "",
    val host: String? = null,
    val level: String? = null,
    val why: String = "",
)

/** A formatting or mention span over a body's text; [s] and [e] count Unicode code points, [e] exclusive (§6.5). */
@Serializable
data class Span(val t: String, val s: Int, val e: Int, val href: String? = null, val addr: String? = null, val lang: String? = null)

@Serializable
data class Body(val text: String = "", val spans: List<Span> = emptyList())

/** A file reference in a message (§6.6). [url] and [thumb] are signed URLs valid for some hours. */
@Serializable
data class FileRef(
    val id: String,
    val mime: String? = null,
    val size: Long? = null,
    val name: String? = null,
    val w: Int? = null,
    val h: Int? = null,
    @SerialName("duration_ms") val durationMs: Long? = null,
    val url: String? = null,
    val thumb: String? = null,
    /** This account may not open it (§6.13, §6.15): there is no [url]. */
    val blocked: Boolean = false,
) {
    val isImage: Boolean get() = mime?.startsWith("image/") == true
    val isVideo: Boolean get() = mime?.startsWith("video/") == true
    val isAudio: Boolean get() = mime?.startsWith("audio/") == true
}

@Serializable
data class From(val addr: String, val device: String? = null)

@Serializable
data class Ts(val sent: String? = null, val recv: String = "")

/** A call (§6.9): in `call.*` events, `GET /sync` `calls`, and under `call` on `hfcp.call` log messages. */
@Serializable
data class Call(
    val id: String = "",
    val conv: String = "",
    val kind: String = "audio",
    val by: String = "",
    val state: String = "ended",
    @SerialName("started_at") val startedAt: String? = null,
    @SerialName("answered_at") val answeredAt: String? = null,
    @SerialName("ended_at") val endedAt: String? = null,
    val participants: List<String> = emptyList(),
    /** Members who declined (§6.9). */
    val declined: List<String> = emptyList(),
    @SerialName("end_reason") val endReason: String? = null,
    /** The caller may leave a message: nobody answered (yet), and the person called takes them (§6.9). */
    @SerialName("takes_voicemail") val takesVoicemail: Boolean = false,
    /** Being recorded now; [recorded] stays once it was, also when the file is deleted (§6.9). */
    val recording: CallRecording? = null,
    val recorded: Boolean = false,
    // Only in a call through a bridge (§10.11, Phone.kt):
    val line: CallLine? = null,
    val remote: CallRemote? = null,
    val transfer: CallTransfer? = null,
    @SerialName("transferred_from") val transferredFrom: CallTransferredFrom? = null,
) {
    /** A call a bridge carries: the far side's state is the server's to say, never who is in the media session. */
    val bridged: Boolean get() = remote != null
    /** The caller is leaving a message: no longer ringing, but it can still be picked up. */
    val voicemail: Boolean get() = remote?.state == "voicemail"
    val video: Boolean get() = kind == "video"
    val ringing: Boolean get() = state == "ringing"
    val ended: Boolean get() = state == "ended"
}

/** A recording in progress: who started it and when. */
@Serializable
data class CallRecording(val by: String = "", val since: String? = null)

/** On `hfcp.recording` messages: the call it is a recording of. */
@Serializable
data class RecordingOf(val call: String = "", val seconds: Int = 0)

/** How this device's media goes (§6.9, Calls profile v2): through the server itself, with no ICE servers at all. */
@Serializable
data class Media(val v: Int = 1, @SerialName("ice_servers") val iceServers: List<kotlinx.serialization.json.JsonElement> = emptyList())

/** `POST /conversations/{id}/call` and `POST /calls/{id}/join`. */
@Serializable
data class CallJoin(val call: Call, val media: Media)

/** A message (§6.5). A tombstone has [deleted] and no body, fallback, files or reactions. */
@Serializable
data class Message(
    val id: String,
    val conv: String = "",
    val n: Long = 0,
    val from: From,
    val ts: Ts = Ts(),
    val type: String = "msg.text",
    val body: Body? = null,
    val fallback: String? = null,
    @SerialName("reply_to") val replyTo: String? = null,
    val files: List<FileRef> = emptyList(),
    val persist: Boolean = true,
    val origin: JsonElement? = null,
    val edited: Boolean = false,
    val deleted: Boolean = false,
    val reactions: Map<String, List<String>> = emptyMap(),
    /** Only on the viewer's own messages: the txn the sending device chose. */
    val txn: String? = null,
    /** On `hfcp.call` messages: the call it records. */
    val call: Call? = null,
    /** A message left when this call wasn't answered (§6.5). */
    val voicemail: Voicemail? = null,
    /** On `hfcp.recording` messages (§6.9). Without [files]: we weren't in that call. */
    val recording: RecordingOf? = null,
    /** What was said in it, as the server wrote it down (§6.9): shown with the player, never instead of it. */
    val transcript: Transcript? = null,
    /** Only on our own: a bridge couldn't deliver it, and why (may be empty, §10.4). */
    val undelivered: String? = null,
    /** On `msg.poll` and `msg.list` (§6.5): the card, as everyone left it. [fallback] says it in words. */
    val poll: Poll? = null,
    val list: SharedList? = null,
    /** A bot's buttons (§11.6). */
    val actions: List<ButtonAction>? = null,
    /** On a bot's answer to a command or a button (§11.7). */
    val interaction: InteractionOf? = null,
) {
    val ephemeral: Boolean get() = !persist
    /** Sent by the server at a time its author chose (§7.1): it doesn't say that they have read the chat. */
    val sentLater: Boolean get() = txn?.startsWith("later:") == true
    val isCall: Boolean get() = type == TYPE_CALL
    val isRecording: Boolean get() = type == TYPE_RECORDING
    /** A message people change together, shown as a card. */
    val isCard: Boolean get() = !deleted && (poll != null || list != null)

    companion object {
        const val TYPE_TEXT = "msg.text"
        const val TYPE_FILE = "msg.file"
        const val TYPE_CALL = "hfcp.call"
        const val TYPE_RECORDING = "hfcp.recording"
        const val TYPE_POLL = "msg.poll"
        const val TYPE_LIST = "msg.list"
    }
}

/** Words often misheard, names above all; [lang] is an ISO 639-1 code. */
@Serializable
data class Transcript(val text: String = "", val lang: String? = null)

/** One entry of the event log (§8). [conv] is null for user-scoped events. */
@Serializable
data class Event(
    val seq: Long = 0,
    val type: String,
    val conv: String? = null,
    val at: String = "",
    val data: JsonElement = JsonNull,
)

@Serializable
data class LoginResult(val token: String, val device: DeviceRef, val user: User)

@Serializable
data class DeviceRef(val id: String, val name: String = "")

/** `GET /me/devices` (§5.3). */
@Serializable
data class Device(
    val id: String,
    val name: String = "",
    @SerialName("created_at") val createdAt: String? = null,
    @SerialName("last_seen") val lastSeen: String? = null,
    val current: Boolean = false,
)

@Serializable
data class SyncSnapshot(
    val seq: Long = 0,
    /** The server's clock, which the times in here are by. */
    val now: String? = null,
    val conversations: List<Conversation> = emptyList(),
    val messages: Map<String, List<Message>> = emptyMap(),
    /** Calls in progress in our conversations (Calls profile). */
    val calls: List<Call> = emptyList(),
)

@Serializable
data class MessagePage(val messages: List<Message> = emptyList(), val more: Boolean = false)

@Serializable
data class EventPage(val next: Long = 0, val now: String? = null, val events: List<Event> = emptyList())

@Serializable
data class SearchResult(val messages: List<Message> = emptyList())

// Event payloads that aren't one of the objects above (§8).
@Serializable
data class MemberAdded(
    val addr: String,
    val by: String = "",
    @SerialName("display_name") val displayName: String = "",
    val role: String = "member",
)

@Serializable
data class MemberRemoved(val addr: String, val by: String = "")

@Serializable
data class ReactionChange(val message: String, val key: String, val addr: String)

@Serializable
data class ReadUpdate(val addr: String, val n: Long)

@Serializable
data class Revoked(val device: String? = null)

@Serializable
data class Typing(val addr: String, val on: Boolean = false)
