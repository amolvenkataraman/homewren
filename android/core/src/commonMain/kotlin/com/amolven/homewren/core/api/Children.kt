// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core.api

import com.amolven.homewren.core.text.DateNames
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.core.text.systemDateNames
import kotlinx.datetime.LocalDateTime
import kotlinx.datetime.LocalDate
import kotlinx.datetime.TimeZone
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull

// Children's accounts (spec §6.13): shapes, and the words for stages, rules, quiet hours, approvals and the log. The
// server enforces all of it; these only say what to show. Web: lib/children.ts.

@Serializable
data class ChildContact(val addr: String, @SerialName("display_name") val displayName: String = "", val network: String? = null) {
    val name: String get() = displayName.ifBlank { Reaching.displayAddr(addr) }

    /** Someone on this server: their address is a bare name. */
    val home: Boolean get() = '@' !in addr && '/' !in addr
}

/** Someone a guardian decided about, or is asked about. */
@Serializable
data class ChildPerson(
    val addr: String,
    @SerialName("display_name") val displayName: String = "",
    val network: String? = null,
    /** `asked`, `approved`, `later` or `blocked`. */
    val state: String = "asked",
    /** Always reachable: quiet hours don't stop them, and calls stay open to them unless calls are off. */
    val always: Boolean = false,
    /** Quiet hours, stages and blocks don't touch them; a guardian can only take them away openly. */
    val trusted: Boolean = false,
    @SerialName("asked_by") val askedBy: ChildContact? = null,
    @SerialName("decided_by") val decidedBy: ChildContact? = null,
    val at: String? = null,
) {
    val contact: ChildContact get() = ChildContact(addr, displayName, network)
    val name: String get() = contact.name
}

@Serializable
data class ChildRules(
    /** `nobody`, `guardians` or `child`. */
    @SerialName("new_people") val newPeople: String = "guardians",
    @SerialName("group_people") val groupPeople: Boolean = false,
    val paired: Boolean = false,
    val links: Boolean = false,
    /** Who they may have calls with ([Children.EVERYONE], [Children.CLOSE], [Children.OFF]); guardians and trusted adults always. */
    val calls: String = Children.EVERYONE,
    /** The same for attachments, sent and opened. */
    val files: String = Children.EVERYONE,
)

/** Clock times, "21:00" to "07:00", in the household's time zone. */
@Serializable
data class QuietSpan(val from: String, val to: String)

@Serializable
data class QuietTimes(val from: String, val to: String, val weekend: QuietSpan? = null) {
    val span: QuietSpan get() = QuietSpan(from, to)

    fun json(): JsonObject = JsonObject(buildMap {
        put("from", JsonPrimitive(from))
        put("to", JsonPrimitive(to))
        weekend?.let { put("weekend", JsonObject(mapOf("from" to JsonPrimitive(it.from), "to" to JsonPrimitive(it.to)))) }
    })
}

@Serializable
data class ChildQuiet(
    val hours: QuietTimes? = null,
    @SerialName("time_zone") val timeZone: String = "",
    val now: Boolean = false,
    val until: String? = null,
    @SerialName("off_until") val offUntil: String? = null,
)

@Serializable
data class ChildGroup(val conv: String, val title: String? = null, val state: String = "")

@Serializable
data class TrustRemoved(val addr: String, @SerialName("display_name") val displayName: String = "", val by: ChildContact? = null, val at: String = "") {
    val name: String get() = ChildContact(addr, displayName).name
    val byName: String get() = by?.name ?: "An admin"
}

@Serializable
data class ChildLog(val at: String = "", val by: ChildContact? = null, val what: String = "", val data: JsonObject? = null)

/** `GET /children` (a guardian's view) and `GET /me/child` (the child's own). */
@Serializable
data class Child(
    val addr: String,
    @SerialName("display_name") val displayName: String = "",
    @SerialName("avatar_url") val avatarUrl: String? = null,
    val stage: String = "approved",
    val rules: ChildRules = ChildRules(),
    val quiet: ChildQuiet = ChildQuiet(),
    val guardians: List<ChildContact> = emptyList(),
    /** I am one of the guardians (an admin sees every child). */
    val mine: Boolean = false,
    val people: List<ChildPerson> = emptyList(),
    val groups: List<ChildGroup> = emptyList(),
    val waiting: Int = 0,
    /** Whom the child asked for as their trusted adult. */
    @SerialName("trust_asks") val trustAsks: List<ChildPerson> = emptyList(),
    /** The last trusted adult someone else took away, until there is a new one. The child is always told. */
    @SerialName("trust_removed") val trustRemoved: TrustRemoved? = null,
    val log: List<ChildLog> = emptyList(),
) {
    val name: String get() = displayName.ifBlank { addr }
    val trusted: List<ChildPerson> get() = people.filter { it.trusted }
}

/** `GET /approvals`: someone new for a child, waiting for a guardian. */
@Serializable
data class Approval(
    val child: ChildContact,
    /** `person`, `group`, `paused` or `trusted`. */
    val kind: String = "person",
    val conv: String? = null,
    val title: String? = null,
    val people: List<ChildContact> = emptyList(),
    @SerialName("asked_by") val askedBy: ChildContact? = null,
) {
    val key: String get() = "$kind ${child.addr} ${conv ?: people.firstOrNull()?.addr}"
    val trust: Boolean get() = kind == "trusted"
}

object Children {
    const val EVERYONE = "everyone"
    const val CLOSE = "close"
    const val OFF = "off"
    const val NEAR_ADULT = "near_adult"

    data class Stage(val id: String, val name: String, val text: String)

    val stages = listOf(
        Stage("family", "Family only", "People on this server, and nobody else."),
        Stage("approved", "Approved contacts", "Everyone new waits for a guardian."),
        Stage("groups", "Friends of approved groups", "Also people from groups you approved."),
        Stage(NEAR_ADULT, "Near-adult", "They decide for themselves. No quiet hours."),
    )

    /** Who calls, and attachments, are for. */
    val scopes = listOf(EVERYONE to "Everyone they can write to", CLOSE to "Home and always reachable", OFF to "Off")

    fun stageName(id: String): String = stages.firstOrNull { it.id == id }?.name ?: id
    fun scopeName(id: String): String = scopes.firstOrNull { it.first == id }?.second ?: id

    /** "Alice", "Alice or Bob", "Alice, Bob or Charlie". */
    fun list(names: List<String>, word: String = "or"): String =
        if (names.size < 2) names.firstOrNull() ?: "an admin" else "${names.dropLast(1).joinToString(", ")} $word ${names.last()}"

    fun guardians(c: Child, word: String = "or"): String = list(c.guardians.map { it.name }, word)

    // ---------------------------------------------------------------- quiet hours

    /** A time on the household's clock. */
    fun clock(iso: String?, timeZone: String, use24: Boolean? = null, names: DateNames = systemDateNames()): String {
        val at = Times.parse(iso) ?: return ""
        // A zone this phone doesn't know ("Local"): its own.
        val zone = runCatching { TimeZone.of(timeZone) }.getOrDefault(TimeZone.currentSystemDefault())
        return Times.time(at, zone, names, use24)
    }

    fun span(s: QuietSpan, use24: Boolean = true, names: DateNames = systemDateNames()): String {
        fun show(t: String) = SendTimes.parseClock(t)?.let { Times.hm(LocalDateTime(LocalDate(2000, 1, 1), it), use24, names) } ?: t
        return "${show(s.from)} to ${show(s.to)}"
    }

    /** "21:00 to 07:00 · Friday and Saturday 22:00 to 08:00". */
    fun quietText(q: QuietTimes?, use24: Boolean = true, names: DateNames = systemDateNames()): String =
        if (q == null) "None" else span(q.span, use24, names) + (q.weekend?.let { " · Friday and Saturday ${span(it, use24, names)}" } ?: "")

    /** Who quiet hours never stop: guardians, trusted adults, "always" people. */
    fun alwaysReachable(c: Child): List<ChildContact> = (c.guardians + c.people.filter { it.always || it.trusted }.map { it.contact }).distinctBy { it.addr }

    /** When what the server said about quiet hours ends, soonest first: ask again then. */
    fun nextChange(children: List<Child>): Long? =
        children.flatMap { listOfNotNull(it.quiet.until, it.quiet.offUntil) }.map(Times::millis).filter { it > 0 }.minOrNull()

    // ---------------------------------------------------------------- what a child's screens leave out (the server decides)

    private fun bare(a: String) = Reaching.displayAddr(a.lowercase())
    private fun atHome(m: Member) = m.network == null && m.bridged == null

    /** A member as the child's settings write them: people at home by their name alone. */
    fun key(m: Member): String = if (atHome(m)) bare(m.addr).substringBefore('@') else bare(m.addr)

    /** Do quiet hours stop the child from writing to these [others] now? */
    fun quietStops(c: Child?, others: List<Member>): Boolean {
        if (c == null || !c.quiet.now) return false
        val free = alwaysReachable(c).map { bare(it.addr) }.toSet()
        return others.isEmpty() || others.any { key(it) !in free }
    }

    /** Does the child's rule for calls, or for attachments, stop them with these [others]? */
    fun stops(c: Child?, rule: String?, others: List<Member>): Boolean {
        if (c == null || rule == null || rule == EVERYONE) return false
        val close = rule == CLOSE
        val free = (c.guardians.map { bare(it.addr) } + c.people.filter { it.trusted || (close && it.always) }.map { bare(it.addr) }).toSet()
        return others.any { it.kind != "bot" && !(close && atHome(it)) && key(it) !in free }
    }

    // ---------------------------------------------------------------- words

    /** What an approval asks, in one line. */
    fun approvalText(a: Approval): String {
        val child = a.child.name
        val who = a.people.map { it.name }
        val some = if (who.size > 3) "${who.take(2).joinToString(", ")} and ${who.size - 2} others" else list(who, "and")
        val group = a.title ?: "a group"
        val asker = a.askedBy
        return when {
            a.trust -> "$child asks for $some as a trusted adult"
            a.kind == "group" -> "$child was added to $group with $some"
            a.kind == "paused" -> "$some joined $group that $child is in. It's hidden from $child until you answer."
            asker != null && asker.addr != a.child.addr -> "${asker.name} wants to add $some to a group with $child"
            asker != null -> "$child wants to chat with $some"
            else -> "$some wants to chat with $child"
        }
    }

    /** The people in an approval: "On this server", or their address and network. */
    fun whereabouts(p: ChildContact): String = if (p.home) "On this server" else "${Reaching.displayAddr(p.addr)} · ${Networks.label(p.network ?: "hfcp")}"

    /** The rules a stage or a guardian set, as the child reads them. */
    fun ruleLines(c: Child): List<String> = buildList {
        val g = guardians(c)
        val r = c.rules
        val family = list((c.guardians + c.trusted.map { it.contact }).map { it.name }, "and")
        add("You can always talk to everyone at home.")
        add(
            when (r.newPeople) {
                "nobody" -> "People from outside can't write to you, unless $g added them."
                "guardians" -> "Someone new from outside? $g has to say yes first."
                else -> "You decide yourself who from outside can write to you."
            },
        )
        if (r.newPeople != "child") {
            if (r.groupPeople) add("People from groups $g approved can write to you.")
            if (r.paired) add("People on servers paired with ours can write to you.")
        }
        if (r.calls == CLOSE) add("You can have calls with people at home and people you can always reach.")
        if (r.calls == OFF) add("Calls are off, except with $family.")
        if (r.files == CLOSE) add("You can send and open attachments with people at home and people you can always reach.")
        if (r.files == OFF) add("Attachments are off, except with $family.")
        add(if (r.links) "You can connect bots and other networks." else "Bots and other networks are off for your account.")
    }

    /** What the child reads about someone they asked for: who is asked, or what was answered. */
    fun answerText(c: Child, p: ChildPerson): String =
        if (p.state == "asked") "Waiting for ${guardians(c)}" else "${p.decidedBy?.name ?: "A guardian"} said ${if (p.state == "later") "not now" else "no"}"

    private fun JsonObject.text(k: String): String = (this[k] as? JsonPrimitive)?.contentOrNull.orEmpty()
    private fun JsonObject.on(k: String): Boolean = (this[k] as? JsonPrimitive)?.booleanOrNull == true

    /** One line of the log, after who did it: "chose Family only". */
    fun logText(l: ChildLog, use24: Boolean = true, names: DateNames = systemDateNames()): String {
        val d = l.data ?: JsonObject(emptyMap())
        val who = d.text("name").ifEmpty { Reaching.displayAddr(d.text("addr")) }.ifEmpty { "someone" }
        val state = d.text("state")
        return when (l.what) {
            "marked" -> "made this a child's account: ${stageName(d.text("stage"))}"
            "unmarked" -> "ended the child's account"
            "stage" -> "chose ${stageName(d.text("stage"))}"
            "guardians" -> "set the guardians: ${list((d["names"] as? JsonArray).orEmpty().mapNotNull { (it as? JsonPrimitive)?.contentOrNull }, "and")}"
            "quiet" -> {
                val q = d["quiet"]?.takeIf { it !is JsonNull }?.let { runCatching { Hfcp.json.decodeFromJsonElement(QuietTimes.serializer(), it) }.getOrNull() }
                if (q != null) "set quiet hours: ${quietText(q, use24, names)}" else "turned quiet hours off"
            }
            "stay_up" -> if (d.on("on")) "lifted quiet hours for the night" else "put quiet hours back"
            "rules" -> "changed the rules: ${rulesChanged(d).joinToString(", ")}"
            "group" -> "${verdict(state)} the group ${d.text("title")}".trim()
            "untrusted" -> "removed $who as a trusted adult" + if (state == "blocked") ", and blocked them" else ""
            "trust_later" -> "said not now to $who as a trusted adult"
            "person" -> when {
                state == "forgotten" -> "removed $who"
                d.on("trusted") -> "added $who as a trusted adult"
                else -> "${verdict(state)} $who" + if (d.on("always")) ", always reachable" else ""
            }
            else -> l.what
        }
    }

    private fun rulesChanged(d: JsonObject): List<String> = buildList {
        fun allowed(k: String, what: String) { if (k in d) add("$what ${if (d.on(k)) "allowed" else "not allowed"}") }
        fun scope(k: String, what: String) = when (d.text(k)) {
            EVERYONE -> add("$what with everyone they can write to")
            CLOSE -> add("$what only at home and with people always reachable")
            OFF -> add("$what off")
            else -> false
        }
        when (d.text("new_people")) {
            "nobody" -> add("nobody new")
            "guardians" -> add("new people wait for a yes")
            "child" -> add("the child decides about new people")
        }
        allowed("group_people", "people from approved groups")
        allowed("paired", "paired servers")
        allowed("links", "bots and other networks")
        scope("calls", "calls")
        scope("files", "attachments")
    }

    private fun verdict(state: String): String = if (state == "later") "said not now to" else state
}
