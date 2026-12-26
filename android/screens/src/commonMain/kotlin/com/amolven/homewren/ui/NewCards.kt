// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.toggleable
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Lists
import com.amolven.homewren.core.api.Polls
import com.amolven.homewren.core.text.Texts
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCheckbox
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.launch

/** At most [n] characters as the server counts them (code points). */
internal fun String.upTo(n: Int): String = substring(0, Texts.offsetByCodePoints(this, n))

/** Sending from a dialog: what it says when it can't, whether it is under way, and the `txn` that makes another try the same message. */
internal class Sending(private val host: String, private val onSent: () -> Unit) {
    var error by mutableStateOf<String?>(null)
    var busy by mutableStateOf(false)
        private set
    private var txn = Texts.newTxn()

    /** Anything typed makes it another message. */
    fun edited() {
        error = null
        txn = Texts.newTxn()
    }

    /** For a tap beside the dialog, or Back: while it is sending only Cancel stops it, since the server may have it already. */
    fun outside(onDismiss: () -> Unit): () -> Unit = { if (!busy) onDismiss() }

    suspend fun send(block: suspend (txn: String) -> Unit) {
        busy = true
        try {
            guarded(host, { error = it }) {
                block(txn)
                onSent()
            }
        } finally {
            busy = false
        }
    }
}

/** A new poll: the question and its choices, with always one empty line more. */
@Composable
fun NewPollDialog(host: String, onDismiss: () -> Unit, onSend: suspend (txn: String, question: String, options: List<String>, multiple: Boolean) -> Unit) {
    var question by rememberSaveable { mutableStateOf("") }
    var options by rememberSaveable { mutableStateOf(arrayListOf("", "", "")) }
    var multiple by rememberSaveable { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val sending = remember { Sending(host, onDismiss) }
    fun send() {
        val typed = Polls.read(options)
        sending.error = if (question.isBlank()) "Write the question first." else typed.error
        if (sending.error == null) scope.launch { sending.send { onSend(it, question, typed.options, multiple) } }
    }
    NDialog(onDismiss = sending.outside(onDismiss), title = "New poll") {
        NTextField(question, { question = it.upTo(Polls.MAX_QUESTION); sending.edited() }, label = "Question", placeholder = "Dinner on Saturday?", imeAction = ImeAction.Next)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            options.forEachIndexed { i, o ->
                NTextField(
                    o,
                    { text ->
                        val next = ArrayList(options)
                        next[i] = text.upTo(Polls.MAX_OPTION)
                        if (next.last().isNotBlank() && next.size < Polls.MAX_OPTIONS) next += ""
                        options = next
                        sending.edited()
                    },
                    label = if (i == 0) "Choices" else null, placeholder = if (i < 2) "Choice ${i + 1}" else "Another choice", imeAction = ImeAction.Next,
                )
            }
        }
        CheckRow("People can choose more than one", multiple) { multiple = it; sending.edited() }
        NMeta("Everyone here sees who chose what.")
        SendRow("Ask", sending, onDismiss, ::send)
    }
}

/** A new shared list: its name and, if there are any yet, its items. */
@Composable
fun NewListDialog(host: String, onDismiss: () -> Unit, onSend: suspend (txn: String, title: String, items: List<String>) -> Unit) {
    var title by rememberSaveable { mutableStateOf("") }
    var items by rememberSaveable { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    val sending = remember { Sending(host, onDismiss) }
    fun send() {
        val list = Lists.toItems(items)
        sending.error = when {
            title.isBlank() -> "Give the list a name first."
            list.size > Lists.MAX_ITEMS -> "A list holds ${Lists.MAX_ITEMS} items; this is ${list.size}."
            else -> null
        }
        if (sending.error == null) scope.launch { sending.send { onSend(it, title, list) } }
    }
    NDialog(onDismiss = sending.outside(onDismiss), title = "New list") {
        NTextField(title, { title = it.upTo(Lists.MAX_TITLE); sending.edited() }, label = "Name", placeholder = "Shopping", imeAction = ImeAction.Next)
        NTextField(items, { items = it; sending.edited() }, label = "Items, one per line", placeholder = "Milk\nEggs", lines = 4)
        NMeta("Everyone here can add to it and tick things off.")
        SendRow("Send", sending, onDismiss, ::send)
    }
}

/** What went wrong, then Cancel and the dialog's own button. */
@Composable
internal fun SendRow(action: String, sending: Sending, onDismiss: () -> Unit, onSend: () -> Unit) {
    sending.error?.let { NMeta(it, color = Nilaya.colors.danger) }
    NButtonRow(modifier = Modifier.fillMaxWidth().padding(top = 4.dp)) {
        NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
        NButton(if (sending.busy) "Sending…" else action, onClick = onSend, enabled = !sending.busy)
    }
}

/** A tick box with its words, in line with a dialog's fields. */
@Composable
internal fun CheckRow(text: String, checked: Boolean, enabled: Boolean = true, onChange: (Boolean) -> Unit) = Row(
    modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 44.dp).toggleable(checked, enabled = enabled, role = Role.Checkbox, onValueChange = onChange),
    verticalAlignment = Alignment.CenterVertically,
    horizontalArrangement = Arrangement.spacedBy(12.dp),
) {
    NCheckbox(checked)
    NText(text, style = Nilaya.type.bodyLarge)
}
