// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.core.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive

// Using bots in a chat (spec §11.5–11.7; web: lib/botcmd.ts): their buttons, their commands, and what became of one.

/** A button under a bot's message; [style] is `default`, `primary` or `danger`. */
@Serializable
data class ButtonAction(val id: String, val label: String, val style: String = "default")

/** On a bot's answer: whose command or button it answers. */
@Serializable
data class InteractionOf(val id: String, val by: String = "", val command: String? = null)

@Serializable
data class CommandChoice(val label: String, val value: JsonPrimitive)

/** [type] is `text`, `integer`, `number`, `boolean` or `user`. */
@Serializable
data class CommandOption(
    val name: String,
    val description: String = "",
    val type: String = "text",
    val required: Boolean = false,
    val choices: List<CommandChoice>? = null,
)

@Serializable
data class BotCommand(val bot: String, val name: String, val description: String = "", val options: List<CommandOption>? = null)

@Serializable
internal data class InteractionStarted(@SerialName("interaction") val id: String)

@Serializable
internal data class InteractionUpdate(val id: String = "", val state: String = "")

/** A command I ran or a button I pressed that the bot hasn't answered. [id] is the server's, once it has said it. */
data class Interaction(
    val key: String,
    val conv: String,
    val bot: String,
    val id: String? = null,
    /** The message whose button was pressed, and which button. */
    val message: String? = null,
    val action: String? = null,
    val state: State = State.Waiting,
) {
    enum class State { Waiting, Working, Silent }
}

object Bots {
    /** What the text before the cursor asks for. */
    sealed interface Typing {
        val q: String

        data class Command(override val q: String) : Typing

        /** [from]: where the `@` is. */
        data class Mention(override val q: String, val from: Int) : Typing
    }

    private val command = Regex("^/([a-z0-9_-]*)$", RegexOption.IGNORE_CASE)
    private val mention = Regex("(?:^|[\\s(])@([^\\s@]{0,40})$")

    /** `/` first in the box asks for commands, `@` at the start of a word for people. */
    fun typing(text: String, cursor: Int = text.length): Typing? {
        val before = text.take(cursor)
        command.find(before)?.let { return Typing.Command(it.groupValues[1].lowercase()) }
        return mention.find(before)?.let { Typing.Mention(it.groupValues[1].lowercase(), before.length - it.groupValues[1].length - 1) }
    }

    fun commands(all: List<BotCommand>, q: String): List<BotCommand> = all.filter { it.name.startsWith(q) }.take(SHOWN)

    /** People whose name has a word that starts with [q], or whose address does. */
    fun people(all: List<Member>, q: String): List<Member> =
        all.filter { m -> q.isEmpty() || m.addr.lowercase().startsWith(q) || m.displayName.lowercase().split(' ').any { it.startsWith(q) } }.take(SHOWN)

    /**
     * The mentions in [text]: every whole `@Name` of someone in [people] (name to address), counted in code points. A
     * name two people share names nobody. Never inside [taken] (links).
     */
    fun mentions(text: String, people: List<Pair<String, String>>, taken: List<Span> = emptyList()): List<Span> {
        val out = ArrayList<Span>()
        // The longest first, so "@Bob Smith" isn't taken for "@Bob".
        val names = people.filter { it.first.isNotBlank() }.distinct().groupBy({ it.first }, { it.second }).filterValues { it.size == 1 }.entries.sortedByDescending { it.key.length }
        for ((name, addr) in names) {
            val needle = "@$name"
            var i = text.indexOf(needle)
            while (i >= 0) {
                val end = i + needle.length
                if ((end == text.length || !wordy(text[end])) && (i == 0 || !wordy(text[i - 1]))) {
                    val s = codePoints(text, i)
                    val e = codePoints(text, end)
                    if ((taken + out).none { s < it.e && it.s < e }) out += Span(t = "mention", s = s, e = e, addr = addr.single())
                }
                i = text.indexOf(needle, end)
            }
        }
        return out.sortedBy { it.s }
    }

    private fun wordy(c: Char) = c.isLetterOrDigit() || c == '_'

    private fun codePoints(text: String, end: Int): Int = (0 until end).count { !(text[it].isLowSurrogate() && it > 0 && text[it - 1].isHighSurrogate()) }

    /** A filled-in command form, or the first thing wrong with it. */
    class Filled(val options: JsonObject, val error: String? = null)

    /** [form] holds what was typed or picked per option; a `boolean` is "true" when ticked. Empty optional ones are left out. */
    fun fill(c: BotCommand, form: Map<String, String>): Filled {
        val out = LinkedHashMap<String, JsonPrimitive>()
        fun wrong(why: String) = Filled(JsonObject(emptyMap()), why)
        for (o in c.options.orEmpty()) {
            val s = form[o.name]?.trim().orEmpty()
            when {
                o.type == "boolean" -> if (o.required || s == "true") out[o.name] = JsonPrimitive(s == "true")
                s.isEmpty() -> if (o.required) return wrong("Fill in “${o.name}”.")
                o.type == "integer" -> out[o.name] = JsonPrimitive(s.toLongOrNull() ?: return wrong("“${o.name}” must be a whole number."))
                o.type == "number" -> out[o.name] = JsonPrimitive(s.replace(',', '.').toDoubleOrNull()?.takeIf { it.isFinite() } ?: return wrong("“${o.name}” must be a number."))
                else -> out[o.name] = JsonPrimitive(s)
            }
        }
        return Filled(JsonObject(out))
    }

    private const val SHOWN = 8
}
