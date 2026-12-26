// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.ItemChange
import com.amolven.homewren.core.api.ListItem
import com.amolven.homewren.core.api.Lists
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Poll
import com.amolven.homewren.core.api.Polls
import com.amolven.homewren.core.sync.ChatSession
import com.amolven.homewren.core.text.Texts
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCheckbox
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NRadio
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

// Messages people change together (spec §6.5): the poll and the shared list as cards in the chat. A tap shows at once
// and is sent in the order it was made; when the server refuses it, the card goes back and [CardEdits] says why.

/** My votes and list changes that the server doesn't have yet, for one chat. */
class CardEdits(private val session: ChatSession?, private val fail: (Exception, String) -> Unit) {
    private val votes = mutableStateMapOf<String, List<Int>>()
    private val items = mutableStateMapOf<String, Map<String, ItemChange>>()
    private val inOrder = Mutex()

    fun poll(m: Message, isMe: (String) -> Boolean, me: String): Poll = m.poll!!.let { p -> votes[m.id]?.let { Polls.chosen(p, isMe, me, it) } ?: p }

    fun list(m: Message): List<ListItem> = Lists.shown(m.list!!.items, items[m.id].orEmpty())

    fun vote(m: Message, options: List<Int>) {
        votes[m.id] = options
        send("Couldn't vote", done = { if (votes[m.id] === options) votes.remove(m.id) }) { vote(m, options) }
    }

    fun close(m: Message) = send("Couldn't close the poll") { closePoll(m) }

    fun put(m: Message, item: String, change: ItemChange, failed: () -> Unit = {}) {
        val mine = show(m, mapOf(item to change))
        send("Couldn't change the list", done = { hide(m, mine) }, failed) { putItem(m, item, change) }
    }

    /** Adds what was typed, one item a line; [failed] gets back what didn't get there. */
    fun add(m: Message, text: String, failed: (String) -> Unit) =
        Lists.toItems(text).forEach { t -> put(m, Texts.newTxn(), ItemChange(text = t), failed = { failed(t) }) }

    /** [ticked]: only the ones still ticked when it gets there. */
    fun remove(m: Message, ids: List<String>, ticked: Boolean = false) {
        val mine = show(m, ids.associateWith { ItemChange(gone = true) })
        send("Couldn't change the list", done = { hide(m, mine) }) { removeItems(m, ids, ticked) }
    }

    private fun show(m: Message, changes: Map<String, ItemChange>): Map<String, ItemChange> {
        val before = items[m.id].orEmpty()
        val now = changes.mapValues { (id, c) -> c.after(before[id]) }
        items[m.id] = before + now
        return now
    }

    /** Only what is still mine: a later change to the same item has its own answer coming. */
    private fun hide(m: Message, mine: Map<String, ItemChange>) {
        val left = items[m.id].orEmpty().filterNot { (id, c) -> mine[id] === c }
        if (left.isEmpty()) items.remove(m.id) else items[m.id] = left
    }

    private fun send(what: String, done: () -> Unit = {}, failed: () -> Unit = {}, block: suspend ChatSession.() -> Unit) {
        val s = session ?: return done()
        s.finish {
            inOrder.withLock {
                val wrong = try {
                    s.block()
                    null
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    e
                }
                // Where the taps are too: both change what is still unsent.
                withContext(Dispatchers.Main) {
                    if (wrong != null) {
                        fail(wrong, what)
                        failed()
                    }
                    done()
                }
            }
        }
    }
}

/** Someone who voted, for their picture on the row. [name] is "You" for me; [initial] is what an avatar without a picture shows. */
data class Voter(val name: String, val initial: String, val avatarUrl: String?, val avatar: String?)

/** What a card needs besides its message. */
class CardView(
    val edits: CardEdits,
    val me: String,
    val isMe: (String) -> Boolean,
    val voter: (String) -> Voter,
    /** The sender or an owner may close a poll. */
    val canClose: Boolean = false,
    /** False when I can't write here now: the card is there to read. */
    val active: Boolean = true,
)

/** The panel a card sits in: quiet, so a long list doesn't shout like a bubble would. */
@Composable
fun Modifier.cardPanel(): Modifier {
    val shape = RoundedCornerShape(20.dp)
    return clip(shape).background(Nilaya.colors.surface).border(1.dp, Nilaya.colors.border, shape)
}

@Composable
fun CardContent(m: Message, card: CardView) = if (m.poll != null) PollCard(m, card) else ListCard(m, card)

/** A poll: its question, a row per choice with who chose it, and how many voted. A tap on a row votes at once. */
@Composable
private fun PollCard(m: Message, card: CardView) {
    val c = Nilaya.colors
    val p = card.edits.poll(m, card.isMe, card.me)
    val votable = card.active && !p.closed
    var closing by remember { mutableStateOf(false) }
    Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        NText(
            if (p.closed) "Poll · closed" else if (p.multiple) "Poll · choose any" else "Poll · choose one",
            style = Nilaya.type.meta, color = c.muted, modifier = Modifier.padding(horizontal = 4.dp),
        )
        NText(p.question, style = Nilaya.type.bodyLargeStrong, modifier = Modifier.padding(start = 4.dp, end = 4.dp, bottom = 2.dp))
        Polls.rows(p, card.isMe).forEachIndexed { i, r ->
            val vote = { card.edits.vote(m, Polls.choose(p, card.isMe, i)) }
            val tap = when {
                !votable -> Modifier
                p.multiple -> Modifier.toggleable(r.mine, role = Role.Checkbox) { vote() }
                else -> Modifier.selectable(r.mine, role = Role.RadioButton) { vote() }
            }
            val share = r.share / 100f
            val bar = if (r.mine || r.won) c.accentSoft else c.surface3
            Row(
                modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 48.dp).clip(RoundedCornerShape(12.dp)).background(c.surface2)
                    .drawBehind { drawRect(bar, size = size.copy(width = size.width * share)) }
                    .then(tap)
                    .semantics(mergeDescendants = true) {
                        stateDescription = listOfNotNull(
                            "${r.votes.size} ${if (r.votes.size == 1) "vote" else "votes"}", if (r.mine) "yours" else null, if (r.won) "most votes" else null,
                            r.votes.joinToString(", ") { card.voter(it).name }.ifEmpty { null },
                        ).joinToString(", ")
                    }
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                when {
                    p.closed -> if (r.mine) NIcon(NIcons.Check, tint = c.accent, size = 20.dp)
                    p.multiple -> NCheckbox(r.mine)
                    else -> NRadio(r.mine)
                }
                NText(r.text, style = if (r.won) Nilaya.type.bodyStrong else Nilaya.type.body, modifier = Modifier.weight(1f))
                if (r.votes.isNotEmpty()) {
                    Faces(r.votes, card.voter)
                    NText("${r.votes.size}", style = Nilaya.type.meta)
                }
            }
        }
        Row(modifier = Modifier.fillMaxWidth().padding(start = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            NText(Polls.turnout(p), style = Nilaya.type.meta, color = c.muted, modifier = Modifier.weight(1f).padding(vertical = 4.dp))
            if (votable && card.canClose) CardAction("Close poll") { closing = true }
        }
    }
    if (closing) ConfirmDialog("Close this poll?", "Nobody can vote after that. The result stays here.", "Close poll", onDismiss = { closing = false }) { card.edits.close(m) }
}

/** The first few people who chose it, overlapping. */
@Composable
private fun Faces(votes: List<String>, voter: (String) -> Voter) {
    Row(horizontalArrangement = Arrangement.spacedBy((-6).dp)) {
        votes.take(3).forEach { a ->
            val v = voter(a)
            Box(modifier = Modifier.size(22.dp).clip(CircleShape).background(Nilaya.colors.surface), contentAlignment = Alignment.Center) {
                PersonAvatar(v.initial, v.avatarUrl, v.avatar, size = 20.dp, key = a)
            }
        }
    }
}

/** A shared list: tick by tapping a line, add at the end; Edit shows fields to change and remove. */
@Composable
private fun ListCard(m: Message, card: CardView) {
    val c = Nilaya.colors
    val l = m.list ?: return
    val items = card.edits.list(m)
    val ticked = items.filter { it.done }
    var editing by rememberSaveable(m.id) { mutableStateOf(false) }
    var adding by rememberSaveable(m.id) { mutableStateOf("") }
    Column(modifier = Modifier.padding(vertical = 8.dp)) {
        Row(modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            NText(l.title, style = Nilaya.type.bodyLargeStrong, modifier = Modifier.weight(1f).padding(vertical = 4.dp))
            if (card.active && items.isNotEmpty()) CardAction(if (editing) "Done" else "Edit") { editing = !editing }
        }
        items.forEach { i ->
            key(i.id) {
                if (editing && card.active) ItemField(i, onText = { card.edits.put(m, i.id, ItemChange(text = it)) }, onRemove = { card.edits.remove(m, listOf(i.id)) })
                else Row(
                    modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 44.dp)
                        .then(if (card.active) Modifier.toggleable(i.done, role = Role.Checkbox) { card.edits.put(m, i.id, ItemChange(done = it)) } else Modifier)
                        .padding(horizontal = 16.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    NCheckbox(i.done)
                    NText(
                        i.text, style = Nilaya.type.bodyLarge.copy(textDecoration = if (i.done) TextDecoration.LineThrough else null),
                        color = if (i.done) c.muted else c.fg, modifier = Modifier.weight(1f),
                    )
                }
            }
        }
        if (items.isEmpty() && !card.active) NText("Nothing on it.", color = c.muted, modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp))
        if (card.active) Row(
            modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 44.dp).padding(start = 16.dp, end = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            fun add(text: String) {
                adding = ""
                card.edits.add(m, text) { back -> if (adding.isEmpty()) adding = back }
            }
            NIcon(NIcons.Plus, tint = c.muted, size = 20.dp)
            CardField(adding, "Add an item", "Add to ${l.title}", Modifier.weight(1f), onSubmit = { add(adding) }) { text ->
                // Several lines are pasted ones: each is an item.
                if ('\n' in text.trim()) add(text) else adding = text.replace("\n", "")
            }
            if (adding.isNotBlank()) CardAction("Add") { add(adding) }
            else if (ticked.isNotEmpty()) CardAction("Clear ticked") { card.edits.remove(m, ticked.map { it.id }, ticked = true) }
        }
    }
}

/** An item while editing: what I changed is sent when I leave it, unless it is what it was. */
@Composable
private fun ItemField(i: ListItem, onText: (String) -> Unit, onRemove: () -> Unit) {
    val c = Nilaya.colors
    var text by remember { mutableStateOf(i.text) }
    // What it said when I began, or null while I'm not in it.
    var was by remember { mutableStateOf<String?>(null) }
    fun save() {
        val now = text.trim()
        if (now.isEmpty()) text = i.text else if (was != null && now != was) onText(now)
        was = null
    }
    Row(modifier = Modifier.fillMaxWidth().padding(start = 12.dp, end = 4.dp, top = 2.dp, bottom = 2.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(
            modifier = Modifier.weight(1f).defaultMinSize(minHeight = 44.dp).clip(RoundedCornerShape(12.dp)).background(c.surface2).padding(horizontal = 12.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            CardField(
                text, "", "Change ${i.text}", Modifier.fillMaxWidth().onFocusChanged { if (it.isFocused) was = text else if (was != null) save() },
                onSubmit = { save(); was = text },
            ) { text = it.replace('\n', ' ').upTo(Lists.MAX_ITEM) }
        }
        NIconButton(NIcons.Close, "Remove ${i.text}", onClick = { was = null; onRemove() }, tint = c.muted, iconSize = 20.dp)
    }
    // Done tapped while still in the field.
    DisposableEffect(Unit) { onDispose { if (was != null) save() } }
}

/** A bare field inside a card. */
@Composable
private fun CardField(value: String, hint: String, label: String, modifier: Modifier, onSubmit: () -> Unit, onText: (String) -> Unit) {
    val c = Nilaya.colors
    Box(modifier = modifier, contentAlignment = Alignment.CenterStart) {
        if (value.isEmpty()) NText(hint, style = Nilaya.type.bodyLarge, color = c.muted, maxLines = 1)
        BasicTextField(
            value, onText, textStyle = Nilaya.type.bodyLarge.copy(color = c.fg), cursorBrush = SolidColor(c.accent), maxLines = 3,
            keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences, imeAction = ImeAction.Done),
            keyboardActions = KeyboardActions(onDone = { onSubmit() }),
            modifier = Modifier.fillMaxWidth().padding(vertical = 10.dp).semantics { contentDescription = label },
        )
    }
}

/** A small text button inside a card. */
@Composable
private fun CardAction(text: String, onClick: () -> Unit) = NText(
    text, style = Nilaya.type.button, color = Nilaya.colors.accent, maxLines = 1,
    modifier = Modifier.clip(RoundedCornerShape(12.dp)).clickable(role = Role.Button, onClick = onClick).padding(horizontal = 8.dp, vertical = 10.dp),
)

/** Asks before something that can't be undone or that others see. */
@Composable
fun ConfirmDialog(title: String, text: String, action: String, onDismiss: () -> Unit, danger: Boolean = false, onConfirm: () -> Unit) {
    NDialog(onDismiss = onDismiss, title = title) {
        NText(text, color = Nilaya.colors.muted)
        NButtonRow(modifier = Modifier.padding(top = 8.dp)) {
            NButton("Cancel", onClick = onDismiss, style = NButtonStyle.Text)
            NButton(action, onClick = { onDismiss(); onConfirm() }, style = if (danger) NButtonStyle.Danger else NButtonStyle.Primary)
        }
    }
}
