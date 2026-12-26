// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

/**
 * What an admin took away from an account (spec §6.15); null limits nothing. The server decides; this picks what the
 * screens show and says it in words (web: lib/limits.ts).
 */
@Serializable
data class AccountLimits(
    /** [HOME] or [OFF]. */
    val calls: String? = null,
    val files: String? = null,
    /** [OFF]: no bots or bridges of their own. */
    val links: String? = null,
    @SerialName("new_per_day") val newPerDay: Int? = null,
    @SerialName("per_hour") val perHour: Int? = null,
) {
    fun json(): JsonObject = JsonObject(buildMap {
        calls?.let { put("calls", JsonPrimitive(it)) }
        files?.let { put("files", JsonPrimitive(it)) }
        links?.let { put("links", JsonPrimitive(it)) }
        newPerDay?.let { put("new_per_day", JsonPrimitive(it)) }
        perHour?.let { put("per_hour", JsonPrimitive(it)) }
    })

    /** What is less than everything, for a row in a list. */
    fun words(): List<String> = buildList {
        calls?.let { add(if (it == OFF) "no calls" else "calls on this server only") }
        files?.let { add(if (it == OFF) "no attachments" else "attachments on this server only") }
        if (links != null) add("no bots or bridges")
        newPerDay?.let { add(if (it > 0) "$it new ${if (it == 1) "person" else "people"} outside a day" else "can’t write first outside") }
        perHour?.let { add(if (it > 0) "$it ${if (it == 1) "message" else "messages"} an hour outside" else "no messages outside") }
    }

    /** The same for the person themselves, as sentences. */
    fun lines(): List<String> = buildList {
        calls?.let { add(if (it == OFF) "Calls are off." else "Calls work only with people on this server.") }
        files?.let { add(if (it == OFF) "Attachments are off: you can’t send or open them." else "You can send and open attachments only with people on this server.") }
        if (links != null) add("You can’t have bots or bridges of your own.")
        newPerDay?.let {
            add(if (it > 0) "You can write to $it new ${if (it == 1) "person" else "people"} outside this server in a day." else "You can answer people outside this server, but not write to them first.")
        }
        perHour?.let {
            add(if (it > 0) "You can send $it ${if (it == 1) "message" else "messages"} an hour to people outside this server." else "You can’t send messages to people outside this server.")
        }
    }

    companion object {
        const val HOME = "home"
        const val OFF = "off"

        /** The choices for calls and for attachments. */
        val rules = listOf(null to "Everyone they can talk to", HOME to "This server only", OFF to "Off")

        /** What a new friend's account can start from: people this household knows, nothing that leaves in bulk. */
        val friendReach = Reaches.VERIFIED
        val friend = AccountLimits(links = OFF, newPerDay = 5, perHour = 60)

        /** Does a rule for calls or attachments stop them in a chat with these [others]? */
        fun stops(rule: String?, others: List<Member>): Boolean =
            rule == OFF || (rule == HOME && others.any { it.network != null || it.bridged != null })

        /** A number field: empty is no limit; [Count.ok] is false when it isn't a whole number. */
        fun readCount(text: String): Count {
            val t = text.trim()
            if (t.isEmpty()) return Count(true, null)
            val n = t.takeIf { s -> s.length <= 6 && s.all { it in '0'..'9' } }?.toInt()
            return Count(n != null && n <= 100_000, n)
        }
    }

    data class Count(val ok: Boolean, val n: Int?)
}

/** What new accounts start with (`new_accounts` in `GET /admin/settings`, §6.15). */
@Serializable
data class NewAccounts(val reach: String = Reaches.OPEN, val limits: AccountLimits = AccountLimits())

/** The part of `GET /admin/settings` this app shows. */
@Serializable
data class AdminSettings(@SerialName("new_accounts") val newAccounts: NewAccounts? = null)
