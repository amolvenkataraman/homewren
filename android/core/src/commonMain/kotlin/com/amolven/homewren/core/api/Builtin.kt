package com.amolven.homewren.core.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

// Built-in bridges (spec §10.10): bridges the server runs itself (the reference server: Matrix). Shapes and pure
// helpers; the calls are in HfcpApi, the screens in BridgesUi.kt (Settings › Bridges) and ReachSettings.kt (Admin).
// A built-in bridge is a Bridge like any other, with `builtin` set: it has no token to show or reissue, and its
// reaches and features are the server's (forbidden to change by hand), so the apps hide those controls for it.

/** A Bridge's `builtin` (§10.10). `account`, `server` and `device` are null until set (the device until logged in). */
@Serializable
data class BuiltinInfo(
    val module: String = "",
    /** The person's account on the network: `@alice:example.org`. */
    val account: String? = null,
    /** Its homeserver's client API, once logged in. */
    val server: String? = null,
    /** The bridge's device there, once logged in. */
    val device: String? = null,
    /** `off`, `paused`, `pending`, `logged_out`, `starting`, `running` or `error`. */
    val state: String = "logged_out",
    /** Why, in a sentence. */
    val note: String? = null,
    /** The device was verified with the account's recovery key or passphrase. */
    val verified: Boolean = false,
)

/** One entry of `GET /me/bridges/builtin`: a built-in network, whether I may use it, and my bridge on it. */
@Serializable
data class BuiltinOffer(
    val net: String,
    val name: String = "",
    val federated: Boolean = false,
    val about: String = "",
    val available: Boolean = false,
    /** Why it isn't available, in a sentence. */
    val why: String? = null,
    val bridge: Bridge? = null,
)

/** `POST /me/bridges {builtin}`, `/login`, `/logout`: `{bridge, warning?}` (no token: the server keeps it). */
@Serializable
data class BuiltinAnswer(val bridge: Bridge, val warning: String? = null)

/** A person an admin chose (`people` in Admin's entry). */
@Serializable
data class BuiltinPerson(val addr: String, @SerialName("display_name") val displayName: String = "")

/** A network's worker process (§10.10): `idle`, `starting`, `running` or `paused`. */
@Serializable
data class BuiltinWorker(
    val state: String = "idle",
    val restarts: Int = 0,
    val note: String? = null,
    val since: String? = null,
    val crypto: String? = null,
)

/** One entry of `GET /admin/bridges/builtin` (and the answer to PATCH and restart). */
@Serializable
data class BuiltinAdmin(
    val net: String,
    val name: String = "",
    val federated: Boolean = false,
    val about: String = "",
    /** `off`, `everyone` or `chosen`. */
    val mode: String = "off",
    val people: List<BuiltinPerson> = emptyList(),
    /** Seconds, 0 to 2 592 000; 0 turns catching up off. */
    @SerialName("catchup_max_age") val catchupMaxAge: Int = Builtin.DEFAULT_AGE,
    /** Messages a chat, 0 to 10 000. */
    @SerialName("catchup_max_events") val catchupMaxEvents: Int = Builtin.DEFAULT_EVENTS,
    val worker: BuiltinWorker? = null,
    /** How many people have set one up. */
    val bridges: Int = 0,
    /** Why the server can't run it at all, in a sentence. */
    val unavailable: String? = null,
)

/** How a built-in bridge's state reads at a glance; each has its own shape, not only a colour. */
enum class BuiltinTone { Good, Busy, Attention, Bad }

/** Who may set up a built-in bridge (Admin). */
enum class BuiltinMode(val wire: String, val label: String) {
    Off("off", "Off"),
    Everyone("everyone", "On for everyone"),
    Chosen("chosen", "Chosen people"),
    ;

    companion object {
        fun of(wire: String?): BuiltinMode = entries.firstOrNull { it.wire == wire } ?: Off
    }
}

object Builtin {
    const val DEFAULT_AGE = 259_200
    const val DEFAULT_EVENTS = 1000
    /** Catch-up bounds (§10.10): 30 days, 10 000 messages a chat. */
    const val MAX_HOURS = 720
    const val MAX_EVENTS = 10_000

    /** Said wherever a password is asked for. */
    const val PASSWORD_NOTE = "Your password is used once to sign in and is not stored."

    /** "Matrix (built in)". */
    fun title(o: BuiltinOffer): String = "${o.name.ifBlank { Networks.label(o.net) }} (built in)"

    /** A built-in bridge: no token, and its reaches and features aren't the owner's to change. */
    fun isBuiltin(b: Bridge?): Boolean = b?.builtin != null

    /** Whether "New token" may be offered (external bridges only). */
    fun canReissueToken(b: Bridge): Boolean = !isBuiltin(b)

    /** Whether the owner may change `reaches` or `features` by hand (external bridges only). */
    fun canEditReaches(b: Bridge): Boolean = !isBuiltin(b)

    /** The state the app shows: waiting for approval wins over whatever the worker says. */
    fun state(b: Bridge): String = when {
        b.needsApproval -> "pending"
        else -> b.builtin?.state ?: "logged_out"
    }

    fun tone(b: Bridge): BuiltinTone = when (state(b)) {
        "running" -> BuiltinTone.Good
        "starting" -> BuiltinTone.Busy
        "error" -> BuiltinTone.Bad
        else -> BuiltinTone.Attention
    }

    /** A short label for the state: "Running", "Logged out". */
    fun stateLabel(b: Bridge): String = when (state(b)) {
        "running" -> "Running"
        "starting" -> "Starting"
        "pending" -> "Waiting for approval"
        "logged_out" -> "Logged out"
        "paused" -> "Paused"
        "off" -> "Turned off"
        "error" -> "Not working"
        else -> "Unknown"
    }

    /**
     * The state as a sentence: the server's `note` when it gives one (it knows why), else ours. [label] is the
     * network's name ("Matrix").
     */
    fun stateLine(b: Bridge, label: String = Networks.label(b.net)): String {
        Bridges.sentence(b.builtin?.note).takeIf { it.isNotEmpty() }?.let { return it }
        return when (state(b)) {
            "running" -> "Running. Your $label chats come in here."
            "starting" -> "Connecting to $label…"
            "pending" -> "Waiting for an admin to approve it."
            "logged_out" -> "Logged out. Log in to get your $label messages here."
            "paused" -> if (b.disabled) "Paused. Nothing comes in or goes out until it is resumed." else "Paused on the server after repeated problems. An admin can restart it."
            "off" -> "An admin turned $label off for you. Your account is kept and resumes when they turn it back on."
            "error" -> "It stopped working. Try logging in again."
            else -> "Its state is unknown."
        }
    }

    /** Whether it holds a session on the network (Log out makes sense). */
    fun loggedIn(b: Bridge): Boolean = b.builtin?.device != null && b.builtin.state != "logged_out"

    /** Whether the main action is "Log in" (rather than "Log in again"). */
    fun needsLogin(b: Bridge): Boolean = state(b) == "logged_out" || state(b) == "error" || b.builtin?.device == null

    /** "@alice:example.org" as typed (with or without the `@`, spaces trimmed), or null when it isn't a Matrix ID. */
    fun matrixAccount(text: String): String? {
        val s = text.trim()
        if (s.isEmpty() || s.any { it.isWhitespace() }) return null
        val id = if (s.startsWith("@")) s else "@$s"
        val local = id.substring(1).substringBefore(':')
        val server = id.substringAfter(':', "")
        if (local.isEmpty() || server.isEmpty() || server.startsWith(".") || ':' in local) return null
        return id
    }

    /** What's wrong with a homeserver URL as typed, or null when it's fine (or empty: it's optional). */
    fun homeserverError(text: String): String? {
        val s = text.trim()
        if (s.isEmpty()) return null
        if (!s.lowercase().startsWith("https://")) return "The homeserver address must start with https://."
        if (s.length <= "https://".length || s.substring(8).startsWith("/")) return "Type the homeserver's address, like https://matrix.example.org."
        return null
    }

    /** A failed login or setup, in the person's words: a wrong password is said plainly, the rest as the server said. */
    fun loginError(e: Throwable, label: String = "Matrix"): String = when {
        e is HfcpException && e.code == "bridge.login" -> Bridges.sentence(e.message).ifEmpty { "$label didn’t accept that password." }
            .let { if (it.startsWith("The server answered")) "$label didn’t accept that password." else it }
        // Starts with a host name ("matrix.org is on…"): as the server said it, not capitalised.
        e is HfcpException && e.code == "transport.third_party" -> e.message.orEmpty().trim()
        e is HfcpException -> Bridges.sentence(e.message).ifEmpty { "Couldn’t connect $label." }
        e.isNetwork -> "Can’t reach the server."
        else -> Bridges.sentence(e.message).ifEmpty { "Couldn’t connect $label." }
    }

    /** What an admin must do, when the account's server is a company HFCP refuses (matrix.org and the like). */
    fun approvalLine(b: Bridge): String {
        val refused = Bridges.refusedHosts(b.reaches)
        if (refused.isEmpty()) return "A server it connects to is run by a company HFCP refuses, so an admin has to approve this bridge before it works."
        val what = if (refused.size == 1) "is a company" else "are companies"
        return "${refused.joinToString(", ") { it.host }} $what HFCP refuses, so an admin has to approve this bridge before it works."
    }

    // ---------------------------------------------------------------- Admin

    /** Seconds → whole hours, as the admin types them. */
    fun hoursOf(seconds: Int): Int = (seconds + 1800) / 3600

    fun secondsOf(hours: Int): Int = hours * 3600

    /** Hours as typed: 0 to 720, or null. */
    fun parseHours(text: String): Int? = text.trim().toIntOrNull()?.takeIf { it in 0..MAX_HOURS }

    /** Messages a chat as typed: 0 to 10 000, or null. */
    fun parseEvents(text: String): Int? = text.trim().replace(",", "").replace(" ", "").toIntOrNull()?.takeIf { it in 0..MAX_EVENTS }

    /** The catch-up rule in a sentence, for the admin's summary. */
    fun catchupLine(a: BuiltinAdmin): String {
        val h = hoursOf(a.catchupMaxAge)
        if (a.catchupMaxAge == 0 || a.catchupMaxEvents == 0) return "Catching up is off: after a gap, chats only say that messages were missed."
        val age = if (h % 24 == 0 && h >= 48) "${h / 24} days" else if (h == 1) "1 hour" else "$h hours"
        val n = if (a.catchupMaxEvents == 1) "1 message" else "${a.catchupMaxEvents} messages"
        return "After a gap, missed messages up to $age back are fetched, at most $n a chat."
    }

    fun workerTone(w: BuiltinWorker?): BuiltinTone = when (w?.state) {
        "running" -> BuiltinTone.Good
        "starting" -> BuiltinTone.Busy
        "paused" -> BuiltinTone.Bad
        else -> BuiltinTone.Attention
    }

    /** "Running · 2 restarts", "Idle: it starts when someone sets one up", "Paused after repeated crashes". */
    fun workerLine(w: BuiltinWorker?): String {
        val base = when (w?.state) {
            null -> "Not started"
            "running" -> "Running"
            "starting" -> "Starting…"
            "paused" -> "Paused after repeated crashes"
            "idle" -> "Idle: it starts when someone is using it"
            else -> w.state.replaceFirstChar { it.uppercase() }
        }
        val restarts = w?.restarts ?: 0
        return if (restarts > 0) "$base · $restarts ${if (restarts == 1) "restart" else "restarts"}" else base
    }

    /** Restart is offered for a paused worker. */
    fun canRestart(w: BuiltinWorker?): Boolean = w?.state == "paused"

    /** "3 people have set it up". */
    fun countLine(n: Int): String = when (n) {
        0 -> "Nobody has set it up yet."
        1 -> "1 person has set it up."
        else -> "$n people have set it up."
    }

    /** The people an admin may choose: people on this server (not bots or bridges' accounts). */
    fun choosable(users: List<AdminUser>): List<AdminUser> =
        users.filter { it.kind == "person" && Bridges.inPeopleLists(it.addr, it.kind) && !it.disabled }
}
