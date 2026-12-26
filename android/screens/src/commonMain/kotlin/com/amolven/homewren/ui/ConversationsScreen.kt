package com.amolven.homewren.ui

import com.amolven.nilaya.ui.NIcon
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.Entry
import com.amolven.homewren.core.api.Child
import com.amolven.homewren.core.api.Children
import com.amolven.homewren.core.api.TrustRemoved
import com.amolven.homewren.core.text.Times
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NFab
import com.amolven.nilaya.ui.NSearchField
import com.amolven.nilaya.ui.NSkeleton
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.width
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NDivider
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya
import com.amolven.homewren.core.text.now
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone

/** What a row shows before its preview (§3 ChatRow line 2). */
enum class RowGlyph { None, Seen, Sending, Image, File }

/** One row of the list, as plain values (so Compose redraws exactly the rows that changed). */
data class ConvRow(
    val id: String,
    val title: String,
    val preview: String,
    val time: String,
    val unread: Int,
    val avatarUrl: String?,
    val avatarId: String?,
    val typing: Boolean,
    /** The external-chat glyph's label ("With people on XMPP"), or null for an HFCP chat. */
    val mark: String? = null,
    val group: Boolean = false,
    val glyph: RowGlyph = RowGlyph.None,
    /** The avatar's colour key: the other person's address, or the conversation's title. */
    val key: String = id,
    /** Chat marks: the other person's network (badge), or how many in a group are on other networks. */
    val network: String? = null,
    val external: Int = 0,
    /** A direct chat's other person's presence (§6.12); null for groups and people without presence. */
    val presence: com.amolven.homewren.core.state.PresenceState? = null,
)

fun convRow(store: ChatStore, e: Entry, now: Instant, zone: TimeZone, use24: Boolean): ConvRow {
    val last = store.lastMessage(e)
    val pending = e.pending.lastOrNull()
    val preview = when {
        store.typingNames(e).isNotEmpty() -> "typing…"
        pending != null -> "You: " + (pending.text ?: pending.fileName ?: "Photo")
        last == null -> if (e.isGroup) "${e.info.members.size} members" else "No messages yet"
        e.isGroup && !last.isCall && !last.deleted -> "${store.nameIn(e, last.from.addr)}: ${store.preview(last)}"
        store.isMe(last.from.addr) && !last.isCall && !last.deleted -> "You: ${store.preview(last)}"
        else -> store.preview(last)
    }
    val other = store.avatarMember(e)
    val at = Times.parse(last?.ts?.recv ?: e.info.createdAt)
    val mine = last != null && store.isMe(last.from.addr)
    val others = e.info.members.filter { !store.isMe(it.addr) }
    val glyph = when {
        pending != null -> RowGlyph.Sending
        last == null || last.deleted || last.isCall -> RowGlyph.None
        last.files.any { it.isImage } -> RowGlyph.Image
        last.files.isNotEmpty() -> RowGlyph.File
        mine && others.isNotEmpty() && others.all { it.readN >= last.n } -> RowGlyph.Seen
        else -> RowGlyph.None
    }
    return ConvRow(
        id = e.id, title = store.title(e), preview = (if (store.typingNames(e).isEmpty()) e.previewPrefix() else "") + preview.replace('\n', ' '),
        time = if (pending != null) "Sending" else at?.let { Times.listTime(it, now, zone, use24 = use24) }.orEmpty(),
        unread = e.unread, avatarUrl = other?.avatarUrl, avatarId = other?.avatar, typing = store.typingNames(e).isNotEmpty(),
        mark = e.markLabel(), group = e.isGroup, glyph = glyph, key = other?.addr ?: store.title(e),
        network = e.directNetwork(store), external = e.externalCount(), presence = store.presenceOf(e),
    )
}

/**
 * The chat list (§4.2): the header ("Chats", the account lock pill, your avatar), the search field, then the rows,
 * most recent first ([selected]: the one open beside the list, on a wide window), and the new-chat button. Empty: an invitation to start one. Before the first sync: skeleton rows.
 */
@Composable
fun ConversationsScreen(chat: ChatHost, nav: Nav, selected: String? = null) {
    val version by chat.store.version.collectAsState()
    val use24 = use24Hour()
    val rows = remember(version) {
        val now = now()
        val zone = TimeZone.currentSystemDefault()
        chat.store.conversations().map { convRow(chat.store, it, now, zone, use24) }
    }
    val me = remember(version) { chat.store.me }
    val requests = remember(version) { chat.store.requests }

    Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.TopCenter) {
        Column(modifier = Modifier.widthIn(max = 720.dp).fillMaxSize()) {
            NAppBar("Chats") {
                if (remember(version) { chat.store.lines.any { it.net == com.amolven.homewren.core.api.Phone.TEL } }) {
                    com.amolven.nilaya.ui.NIconButton(NIcons.Keypad, "Call a number", onClick = { nav.push(Route.DialPad) })
                }
                AccountLockPill(chat, Modifier.padding(horizontal = 4.dp))
                Box(
                    modifier = Modifier.size(48.dp).clip(CircleShape)
                        .clickable(role = Role.Button, onClickLabel = "Account and settings") { nav.push(Route.Account) },
                    contentAlignment = Alignment.Center,
                ) {
                    PersonAvatar(
                        me?.displayName ?: "Account", me?.avatarUrl, me?.avatar, size = 36.dp, key = me?.addr ?: "alice",
                        presence = remember(version) { me?.let { chat.store.presenceOf(it.addr) } },
                    )
                }
            }
            LocalCallBar.current()
            val empty = chat.store.ready && rows.isEmpty()
            if (!empty) {
                NSearchField(
                    "", "Search chats and messages", Modifier.padding(start = 16.dp, end = 16.dp, bottom = 8.dp),
                    onClick = { nav.push(Route.Search) },
                )
            }
            StatusBanners(chat)
            if (!chat.store.ready) {
                LoadingRows()
                return@Column
            }
            // Children's accounts (§6.13): who waits for my yes; on a child's own account, its rules.
            val approvals = remember(version) { chat.store.approvals }
            if (approvals.isNotEmpty()) NoticeRow(
                NIcons.People, "For ${Children.list(approvals.map { it.child.name }.distinct().sorted(), "and")}",
                if (approvals.size == 1) Children.approvalText(approvals[0]) else "${approvals.size} people or groups wait for your yes", approvals.size, onClick = { nav.push(Route.Approvals) },
            )
            remember(version) { chat.store.myChild }?.let { MyRulesRow(it, chat, use24) { nav.push(Route.MyRules) } }
            if (requests.isNotEmpty()) RequestsRow(requests, onClick = { nav.push(Route.Requests) })
            if (empty) {
                Column(
                    modifier = Modifier.fillMaxWidth().weight(1f).padding(horizontal = 32.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterVertically),
                ) {
                    Box(
                        modifier = Modifier.padding(bottom = 16.dp).size(96.dp).clip(RoundedCornerShape(32.dp)).background(Nilaya.colors.accentSoft),
                        contentAlignment = Alignment.Center,
                    ) { NIcon(NIcons.Chat, tint = Nilaya.colors.accent, size = 44.dp) }
                    NText("No conversations yet", style = Nilaya.type.title.copy(textAlign = TextAlign.Center))
                    NText(
                        "Start one with someone in your household. Everything you send stays on your own server.",
                        color = Nilaya.colors.muted, style = Nilaya.type.body.copy(textAlign = TextAlign.Center),
                    )
                    NButton("New chat", onClick = { nav.push(Route.NewChat) }, modifier = Modifier.padding(top = 12.dp), icon = NIcons.NewChat)
                }
                return@Column
            }
            LazyColumn(modifier = Modifier.weight(1f), contentPadding = PaddingValues(bottom = 88.dp)) {
                items(rows, key = { it.id }) { row ->
                    ConversationRow(row, selected = row.id == selected, onClick = { nav.push(Route.ChatRoute(row.id)) })
                }
            }
        }
        if (chat.store.ready && rows.isNotEmpty()) {
            NFab(NIcons.NewChat, "New chat", onClick = { nav.push(Route.NewChat) }, modifier = Modifier.align(Alignment.BottomEnd).padding(16.dp))
        }
    }
}

/**
 * Pending message requests (§6.10) as a row above the chats, in the chat row's shape: a 48 dp accent tile, "Message
 * requests" and who is asking, the count as a badge. Opens Settings › Message requests.
 */
@Composable
private fun RequestsRow(requests: List<com.amolven.homewren.core.api.RequestInfo>, onClick: () -> Unit) {
    val names = requests.map { r -> r.from.displayName.ifBlank { r.from.addr } }.distinct()
    val who = when (names.size) {
        1 -> "From ${names[0]}"
        2 -> "From ${names[0]} and ${names[1]}"
        else -> "From ${names[0]}, ${names[1]} and ${names.size - 2} more"
    }
    NoticeRow(NIcons.PersonAdd, "Message requests", who, requests.size, onClick)
}

/**
 * On a child's account (§6.13): the way to the rules, and that it is quiet now. When a guardian took a trusted adult
 * away, it says so until the rules were opened: the child must hear it without looking for it.
 */
@Composable
private fun MyRulesRow(child: Child, chat: ChatHost, use24: Boolean, onClick: () -> Unit) {
    val news = child.trustRemoved?.takeIf { !chat.warningsAcknowledged(trustRemovedKey(it)) }
    NoticeRow(
        NIcons.Shield, "Your rules",
        when {
            news != null -> "${news.byName} removed ${news.name} as your trusted adult."
            child.quiet.now -> "Quiet hours until ${Children.clock(child.quiet.until, child.quiet.timeZone, use24)}"
            else -> "Set by ${Children.guardians(child, "and")}"
        },
        count = 0, onClick, strong = news != null,
    )
}

/** Under this the app remembers that the child has read who took their trusted adult away. */
internal fun trustRemovedKey(r: TrustRemoved): String = "trust-removed ${r.addr} ${r.at}"

/** A row above the chats for something that waits: an icon, what it is, a line about it and how many. */
@Composable
private fun NoticeRow(icon: NIcons, title: String, text: String, count: Int, onClick: () -> Unit, strong: Boolean = false) {
    val c = Nilaya.colors
    Row(
        modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 72.dp)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = "$title${if (count > 0) ", $count waiting" else ""}. $text" }
            .padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(modifier = Modifier.size(48.dp).clip(CircleShape).background(c.accentSoft), contentAlignment = Alignment.Center) {
            NIcon(icon, tint = c.onAccentSoft, size = 24.dp)
        }
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            NText(title, style = Nilaya.type.bodyLargeStrong, maxLines = 1)
            NText(text, style = if (strong) Nilaya.type.bodyStrong else Nilaya.type.body, color = if (strong) c.fg else c.muted, maxLines = if (strong) 3 else 1)
        }
        UnreadBadge(count)
        NIcon(NIcons.ChevRight, tint = c.muted, size = 20.dp)
    }
}

/** A chat row (§3 ChatRow): 72 dp at least, the avatar, name and time, then a status glyph, the preview and the badge. */
@Composable
private fun ConversationRow(row: ConvRow, selected: Boolean, onClick: () -> Unit) {
    val c = Nilaya.colors
    val unread = row.unread > 0
    Row(
        modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = 72.dp)
            .then(if (selected) Modifier.background(c.surface2) else Modifier)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) {
                contentDescription = listOfNotNull(com.amolven.homewren.core.state.Presence.describe(row.title, row.presence), if (unread) "${row.unread} unread" else null, row.preview, row.time, row.mark).joinToString(". ")
            }
            .padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        PersonAvatar(row.title, row.avatarUrl, row.avatarId, size = 48.dp, group = row.group, key = row.key, network = row.network, external = row.external, presence = row.presence)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(modifier = Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    NText(row.title, modifier = Modifier.weight(1f, fill = false), maxLines = 1, style = Nilaya.type.bodyLargeStrong)
                }
                NText(
                    row.time, maxLines = 1,
                    style = if (unread) Nilaya.type.label else Nilaya.type.meta, color = if (unread) c.accent else c.muted,
                )
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                val glyph = when (row.glyph) {
                    RowGlyph.Seen -> NIcons.Checks
                    RowGlyph.Sending -> NIcons.History
                    RowGlyph.Image -> NIcons.Image
                    RowGlyph.File -> NIcons.File
                    RowGlyph.None -> null
                }
                if (glyph != null && !row.typing) NIcon(glyph, tint = c.muted, size = 16.dp)
                NText(
                    row.preview, modifier = Modifier.weight(1f), maxLines = 1, style = Nilaya.type.body,
                    color = if (row.typing) c.accent else if (unread) c.fg else c.muted,
                )
                UnreadBadge(row.unread)
            }
        }
    }
}

/** Before the first sync (§3 Skeleton): eight rows' shapes, pulsing; TalkBack hears "Loading chats". */
@Composable
private fun LoadingRows() {
    Column(modifier = Modifier.fillMaxWidth().semantics(mergeDescendants = true) { contentDescription = "Loading chats" }) {
        listOf(130, 90, 150, 110, 170, 100, 140, 120).forEach { w ->
            Row(
                modifier = Modifier.fillMaxWidth().height(72.dp).padding(horizontal = 16.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                NSkeleton(Modifier.size(48.dp), circle = true)
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    NSkeleton(Modifier.width(w.dp).height(12.dp))
                    NSkeleton(Modifier.width((w + 90).dp).height(10.dp))
                }
            }
        }
    }
}
