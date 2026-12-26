// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.BotCommand
import com.amolven.homewren.core.api.Bots
import com.amolven.homewren.core.api.ButtonAction
import com.amolven.homewren.core.api.Interaction
import com.amolven.homewren.core.api.Member
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject

// Using bots in a chat (spec §11.8; web: components/BotTools.tsx): the buttons under a bot's message, what `/` and `@`
// offer over the message box, the form for a command's options, and the line that says a bot is answering.

/** The buttons under a bot's message. [pressed]: the one that isn't answered yet. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun MessageButtons(actions: List<ButtonAction>, pressed: String?, enabled: Boolean, onPress: (String) -> Unit) {
    FlowRow(modifier = Modifier.padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        actions.forEach { a ->
            NButton(
                if (a.id == pressed) "${a.label}…" else a.label, onClick = { onPress(a.id) }, enabled = enabled && pressed == null, compact = true,
                style = when (a.style) {
                    "primary" -> NButtonStyle.Primary
                    "danger" -> NButtonStyle.DangerOutlined
                    else -> NButtonStyle.Secondary
                },
            )
        }
    }
}

/** "Chores is answering…", "Chores didn't respond." */
@Composable
internal fun InteractionLines(list: List<Interaction>, nameOf: (String) -> String, onDismiss: (Interaction) -> Unit) {
    list.forEach { i ->
        Row(modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 32.dp).padding(start = 16.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            NIcon(if (i.state == Interaction.State.Silent) NIcons.Alert else NIcons.Bot, tint = Nilaya.colors.muted, size = 16.dp)
            NMeta(
                nameOf(i.bot) + when (i.state) {
                    Interaction.State.Waiting -> " is answering…"
                    Interaction.State.Working -> " is working on it…"
                    Interaction.State.Silent -> " didn’t respond."
                },
                modifier = Modifier.weight(1f), maxLines = 1,
            )
            if (i.state == Interaction.State.Silent) NIconButton(NIcons.Close, "Dismiss", onClick = { onDismiss(i) }, tint = Nilaya.colors.muted)
        }
    }
}

/**
 * What the text at the cursor asks for: `/` first lists the bots' commands ([load]; null while they can't be used), `@`
 * lists the [people] here.
 */
@Composable
internal fun Suggestions(
    text: String, cursor: Int, people: List<Member>, nameOf: (String) -> String, load: (suspend () -> List<BotCommand>)?, onCommand: (BotCommand) -> Unit,
    set: (String, Int) -> Unit,
) {
    val typing = Bots.typing(text, cursor) ?: return
    if (typing is Bots.Typing.Command) {
        if (load == null || people.none { it.kind == "bot" }) return
        var all by remember { mutableStateOf<List<BotCommand>>(emptyList()) }
        LaunchedEffect(Unit) {
            all = try {
                load()
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                emptyList() // What was typed can still be sent as a message.
            }
        }
        Panel(Bots.commands(all, typing.q)) { c ->
            SuggestionRow(onClick = { onCommand(c) }) {
                NIcon(NIcons.Bot, tint = Nilaya.colors.muted, size = 20.dp)
                Column(modifier = Modifier.weight(1f)) {
                    NText("/${c.name}", style = Nilaya.type.bodyStrong, maxLines = 1)
                    if (c.description.isNotBlank()) NMeta(c.description, maxLines = 1)
                }
                NMeta(nameOf(c.bot), maxLines = 1)
            }
        }
    } else if (typing is Bots.Typing.Mention) {
        val found = Bots.people(people, typing.q)
        // Written out already: nothing left to offer.
        if (found.size == 1 && nameOf(found[0].addr).equals(typing.q, ignoreCase = true)) return
        Panel(found) { m ->
            val name = nameOf(m.addr)
            SuggestionRow(onClick = { ("@$name ").let { set(text.replaceRange(typing.from, cursor, it), typing.from + it.length) } }) {
                PersonAvatar(name, m.avatarUrl, m.avatar, size = 28.dp, key = m.addr)
                NText(name, modifier = Modifier.weight(1f), maxLines = 1)
                if (m.kind == "bot") NTag("Bot")
            }
        }
    }
}

@Composable
private fun <T> Panel(list: List<T>, row: @Composable (T) -> Unit) {
    if (list.isEmpty()) return
    val shape = RoundedCornerShape(16.dp)
    Column(
        modifier = Modifier.padding(start = 4.dp, bottom = 8.dp).fillMaxWidth().clip(shape).background(Nilaya.colors.surface).border(1.dp, Nilaya.colors.border, shape)
            .heightIn(max = 240.dp).verticalScroll(rememberScrollState()),
    ) { list.forEach { row(it) } }
}

@Composable
private fun SuggestionRow(onClick: () -> Unit, content: @Composable androidx.compose.foundation.layout.RowScope.() -> Unit) = Row(
    modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 48.dp).clickable(role = Role.Button, onClick = onClick).padding(horizontal = 16.dp, vertical = 6.dp),
    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp), content = content,
)

/** A command, its options and Run. [people]: address to name, for an option that asks for a person. */
@Composable
fun CommandDialog(
    c: BotCommand, bot: String, people: List<Pair<String, String>>, host: String, onDismiss: () -> Unit, onRun: suspend (txn: String, options: JsonObject) -> Unit,
) {
    var form by remember { mutableStateOf(emptyMap<String, String>()) }
    val scope = rememberCoroutineScope()
    val sending = remember { Sending(host, onDismiss) }
    fun set(name: String, value: String) {
        form = form + (name to value)
        sending.edited()
    }
    NDialog(onDismiss = sending.outside(onDismiss), title = "/${c.name}") {
        NMeta(listOf(c.description, bot).filter { it.isNotBlank() }.joinToString(" · "))
        c.options.orEmpty().forEach { o ->
            val label = o.name + (if (o.description.isBlank()) "" else " · ${o.description}") + if (o.required || o.type == "boolean") "" else " (optional)"
            val value = form[o.name].orEmpty()
            val pick = o.choices?.map { it.value.content to it.label } ?: people.takeIf { o.type == "user" }
            when {
                o.type == "boolean" -> CheckRow(label, value == "true") { set(o.name, it.toString()) }
                pick != null -> Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    NText(label, style = Nilaya.type.section)
                    // A second tap takes it back.
                    pick.forEach { (v, name) -> OptionCard(name, null, selected = value == v) { set(o.name, if (value == v) "" else v) } }
                }
                else -> NTextField(
                    value, { set(o.name, it.upTo(if (o.type == "text") 2000 else 32)) }, label = label, imeAction = ImeAction.Next,
                    keyboardType = when (o.type) { "integer" -> KeyboardType.Number; "number" -> KeyboardType.Decimal; else -> KeyboardType.Text },
                )
            }
        }
        SendRow("Run", sending, onDismiss) {
            val filled = Bots.fill(c, form)
            sending.error = filled.error
            if (filled.error == null) scope.launch { sending.send { onRun(it, filled.options) } }
        }
    }
}
