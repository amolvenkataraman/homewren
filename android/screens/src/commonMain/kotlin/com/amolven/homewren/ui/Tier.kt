package com.amolven.homewren.ui

import com.amolven.homewren.core.api.memberNetwork

import androidx.compose.foundation.border
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Feature
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.external
import com.amolven.homewren.core.api.missing
import com.amolven.homewren.core.state.Entry
import com.amolven.homewren.core.state.networks
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NNetworkChip
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya

/*
 * HFCP chat vs external chat. The server says which (`tier`, `features`); the app never guesses from what app someone
 * uses. An external chat gets one small mark (ChatMark: a chip under the header's title, a glyph on its chat-list row);
 * any chat whose `features` lacks something the app supports, external or an older HFCP server, gets the notice.
 */

/** Where a [ChatMark] goes: under the conversation's title, or on its chat-list row. */
enum class MarkPlace { Header, List }

/** A feature's name and icon, as the notice and the info screen list it. */
val Feature.title: String
    get() = when (this) {
        Feature.Reactions -> "Reactions"
        Feature.Replies -> "Replies"
        Feature.Edit -> "Editing messages"
        Feature.Delete -> "Deleting for everyone"
        Feature.Read -> "Read receipts"
        Feature.Pins -> "Pinned messages"
        Feature.Ephemeral -> "Disappearing messages"
        Feature.Files -> "Photos and files"
        Feature.Polls -> "Polls"
        Feature.Calls -> "Voice and video calls"
        Feature.Lists -> "Shared lists"
        Feature.SharedHistory -> "Sharing earlier history"
        Feature.Later -> "Send later"
        Feature.Bots -> "Bots and commands"
    }

val Feature.icon: NIcons
    get() = when (this) {
        Feature.Reactions -> NIcons.Smile
        Feature.Replies -> NIcons.Reply
        Feature.Edit -> NIcons.Edit
        Feature.Delete -> NIcons.Trash
        Feature.Read -> NIcons.Check
        Feature.Pins -> NIcons.Pushpin
        Feature.Ephemeral -> NIcons.Timer
        Feature.Files -> NIcons.Attach
        Feature.Polls -> NIcons.Poll
        Feature.Calls -> NIcons.Phone
        Feature.Lists -> NIcons.Checklist
        Feature.SharedHistory -> NIcons.People
        Feature.Later -> NIcons.Clock
        Feature.Bots -> NIcons.Bot
    }

/** The one line under a chat's title, or null for an HFCP chat: "XMPP · jabber.org". */
fun Entry.markText(): String? = if (info.external) Networks.summary(networks()) else null

/** Chat marks: the other person's network in a direct chat, for the badge on their avatar; null on HFCP and in groups. */
fun Entry.directNetwork(store: com.amolven.homewren.core.state.ChatStore): String? =
    if (isGroup || !info.external) null else store.others(this).firstOrNull()?.let { info.memberNetwork(it) }

/** Chat marks: how many people in a group are on other networks (the count on the group's avatar). */
fun Entry.externalCount(): Int = if (!isGroup || !info.external) 0 else info.members.count { info.memberNetwork(it) != null }

/** Chat marks: the start of a list preview, "XMPP · " or "2 networks · "; empty for HFCP chats. */
fun Entry.previewPrefix(): String {
    if (!info.external) return ""
    val nets = networks()
    return when (nets.size) {
        0 -> "Another network · "
        1 -> "${nets[0].label} · "
        else -> "${nets.size} networks · "
    }
}

/**
 * Chat marks: the line under the chat's name. A person on another network: "on XMPP · frank@jabber.org"; a group with
 * people on other networks: "3 people · on XMPP and WhatsApp too". Null for HFCP chats.
 */
fun Entry.networkSubtitle(store: com.amolven.homewren.core.state.ChatStore): String? {
    if (!info.external) return null
    val nets = networks().map { it.label }.distinct()
    val on = if (nets.isEmpty()) "another network" else nets.joinToString(", ").let { j ->
        if (nets.size > 1) nets.dropLast(1).joinToString(", ") + " and " + nets.last() else j
    }
    if (isGroup) return "${info.members.size} people · on $on too"
    val other = store.others(this).firstOrNull()
    // A bridged person: how their network knows them ("bob:matrix.org"), never the HFCP-side address.
    val where = other?.bridged?.remote?.takeIf { it.isNotBlank() }
        ?: other?.addr?.let { a -> if (com.amolven.homewren.core.api.Bridges.isBridgedAddr(a)) com.amolven.homewren.core.api.Bridges.stripDomain(a, store.discovery?.domain).substringAfter('/') else a }
    // A phone number: "Phone · +1 415 555 0123", or only "Phone" when the number is already the name.
    com.amolven.homewren.core.api.Phone.numberOf(other?.addr)?.let { n ->
        val pretty = com.amolven.homewren.core.api.Phone.pretty(n)
        return listOfNotNull(if (info.callsOnly) "Phone, calls only" else "Phone", pretty.takeIf { it != other?.displayName }).joinToString(" · ")
    }
    return listOfNotNull("on $on", where).joinToString(" · ")
}

/** For the chat-list glyph's TalkBack label: "With people on XMPP". */
fun Entry.markLabel(): String? = if (info.external) "With people on " + networks().joinToString(", ") { it.label }.ifEmpty { "another network" } else null

/**
 * The external-chat mark, in one place so it can be swapped: a small bordered chip with the network glyph under the
 * header's title, or the glyph alone on a chat-list row. Nothing for HFCP chats. [text] is [Entry.markText] or
 * [Entry.markLabel].
 */
@Composable
fun ChatMark(text: String?, place: MarkPlace, modifier: Modifier = Modifier) {
    if (text == null) return
    val c = Nilaya.colors
    when (place) {
        MarkPlace.List -> NIcon(NIcons.Globe, tint = c.muted, size = 16.dp, description = text, modifier = modifier)
        MarkPlace.Header -> NNetworkChip(text, modifier = modifier.semantics(mergeDescendants = true) { contentDescription = "Another network: $text" })
    }
}

/** Why features are missing, in one line: another network if the chat is external, else an older server. */
fun Entry.missingReason(): String =
    if (info.external) {
        val nets = networks().map { it.label }.distinct()
        "Someone here is on ${if (nets.isEmpty()) "another network" else nets.joinToString(" and ")}, which doesn't support these."
    } else "Another server in this chat doesn't support these yet."

/**
 * The neutral one-line notice under the header when this chat's `features` lacks something the app supports
 * (another network, or an older HFCP server). "Read more" lists them and why. Dismissed per chat and per set of
 * missing features, so a change brings it back; [dismissed] and [onDismiss] keep that across restarts.
 */
@Composable
fun FeatureNotice(
    e: Entry,
    dismissed: (String) -> Boolean,
    onDismiss: (String) -> Unit,
    readMoreOpen: Boolean = false,
    own: List<String>? = null,
) {
    val missing = remember(e.info, own) { e.info.missing(own) }
    if (missing.isEmpty()) return
    val key = "features:${e.id}:" + missing.joinToString(",") { it.wire }
    var hidden by remember(key) { mutableStateOf(dismissed(key)) }
    if (hidden) return
    var open by rememberSaveable(key) { mutableStateOf(readMoreOpen) }
    val c = Nilaya.colors
    val shape = RoundedCornerShape(16.dp)
    // §3 Feature-gating notice: a card under the header (margin 0 12 4): info, the line, "Why", close.
    Column(
        modifier = Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, bottom = 4.dp)
            .clip(shape).background(c.surface).border(1.dp, c.border, shape)
            .padding(start = 16.dp, end = 0.dp, bottom = if (open) 14.dp else 0.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(modifier = Modifier.defaultMinSize(minHeight = 48.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            NIcon(NIcons.Info, tint = c.muted, size = 20.dp, description = null)
            NText("Some features aren't available here.", style = Nilaya.type.body, color = c.fg, modifier = Modifier.weight(1f), maxLines = 2)
            NText(
                if (open) "Less" else "Why", style = Nilaya.type.button, color = c.accent, maxLines = 1,
                modifier = Modifier.clip(RoundedCornerShape(50))
                    .clickable(role = Role.Button, onClickLabel = if (open) "Show less" else "Read more") { open = !open }
                    .semantics { stateDescription = if (open) "Expanded" else "Collapsed" }
                    .padding(horizontal = 8.dp, vertical = 14.dp),
            )
            androidx.compose.foundation.layout.Box(
                modifier = Modifier.size(Nilaya.touch).clip(CircleShape)
                    .clickable(role = Role.Button, onClickLabel = "Dismiss") { onDismiss(key); hidden = true },
                contentAlignment = Alignment.Center,
            ) { NIcon(NIcons.Close, tint = c.muted, size = 20.dp, description = "Dismiss") }
        }
        if (open) {
            Column(modifier = Modifier.padding(start = 30.dp, end = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                FeatureList(missing)
                NText(e.missingReason(), style = Nilaya.type.meta, color = c.muted)
            }
        }
    }
}

@Composable
private fun FeatureList(missing: List<Feature>) {
    missing.forEach { f ->
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            NIcon(f.icon, tint = Nilaya.colors.muted, size = 18.dp, description = null)
            NText(f.title, style = Nilaya.type.body, maxLines = 1)
        }
    }
}

/**
 * The info screen's section: which network the chat reaches ("Network"), and what isn't available here and why.
 * Nothing for an HFCP chat with every feature.
 */
@Composable
fun ChatSection(e: Entry, own: List<String>? = null) {
    val missing = remember(e.info, own) { e.info.missing(own) }
    val mark = e.markText()
    if (mark == null && missing.isEmpty()) return
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        NSectionLabel(if (mark != null) "Network" else "Features")
        if (mark != null) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                NIcon(NIcons.Globe, tint = Nilaya.colors.muted, size = 18.dp, description = null)
                NText("This chat includes people on $mark.")
            }
        }
        if (missing.isNotEmpty()) {
            NMeta("Not available here:")
            FeatureList(missing)
            NMeta(e.missingReason())
        }
    }
}
