// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.amolven.homewren.core.api.Interaction
import com.amolven.homewren.core.api.BotCommand
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.Feature
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.Later
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Networks
import com.amolven.homewren.core.api.Upload
import com.amolven.homewren.core.api.external
import com.amolven.homewren.core.api.has
import com.amolven.homewren.core.api.memberNetwork
import com.amolven.homewren.core.api.missing
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.calls.Calls
import com.amolven.homewren.core.state.ChatStore
import com.amolven.homewren.core.state.Timeline
import com.amolven.homewren.core.state.networks
import com.amolven.homewren.core.text.Texts
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.core.text.now
import com.amolven.homewren.session.ChatBase
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NNotices
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya
import com.amolven.nilaya.ui.mutedBubbles
import com.amolven.nilaya.ui.reducedBubbles
import kotlinx.coroutines.CancellationException
import kotlinx.serialization.json.JsonObject
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone
import kotlinx.datetime.toLocalDateTime

/** A file the person picked, as the composer shows it before it is sent. */
interface Attachment : Upload {
    val isImage: Boolean

    /** What the image loader reads for its preview: a content or file URI. */
    val preview: String
}

/** What the chat screen needs from the device it runs on. The Android app and the desktop app each have one. */
interface ChatDevice {
    /** Opens a file from a message with the system's app for it. */
    fun openFile(file: FileRef)
    fun copy(text: String)

    /** The file picked before, from its [Attachment.preview]; null when it can't be read any more. */
    fun attachment(preview: String): Attachment? = null

    /** The composer: the shared [Composer] with the device's own file pickers. */
    @Composable fun Composer(state: ComposerState)

    /** A photo, full size and zoomable, with Reply, React and Save. */
    @Composable fun ImageViewer(
        f: FileRef, onDismiss: () -> Unit, title: String?, subtitle: String?, caption: String?, onReply: (() -> Unit)?, onReact: (() -> Unit)?,
    )

    /** A video, full screen with playback controls, Reply, React and Save. */
    @Composable fun VideoViewer(
        f: FileRef, onDismiss: () -> Unit, title: String?, subtitle: String?, caption: String?, onReply: (() -> Unit)?, onReact: (() -> Unit)?,
    ) {
        androidx.compose.runtime.LaunchedEffect(f.id) {
            openFile(f)
            onDismiss()
        }
    }

    // Calls (§6.9): how to make them is the app's.

    /** A call can be started here now (the server has them, and we're not in one). */
    @Composable fun canCall(): Boolean

    /** Asks the server whether [conv] has a call in progress. */
    fun checkCall(conv: String)
    fun callBack(conv: String, kind: String)
    fun leaveMessage(call: Call)

    /** The call buttons in the chat's bar. */
    @Composable fun CallButtons(conv: String)

    /** "Voice call in progress · Join", when there is one this device isn't in. */
    @Composable fun JoinCallBar(conv: String)
}

/** Back to the newest message (§4.4): 40 dp, `sf2`, a chevron down, and the unread count as a badge. */
@Composable
private fun JumpToLatest(unread: Int, modifier: Modifier, onClick: () -> Unit) {
    Box(modifier = modifier) {
        Box(
            modifier = Modifier.padding(top = 8.dp).size(40.dp).shadow(3.dp, CircleShape).clip(CircleShape).background(Nilaya.colors.surface2)
                .clickable(role = Role.Button, onClickLabel = "Jump to the latest message", onClick = onClick),
            contentAlignment = Alignment.Center,
        ) { NIcon(NIcons.ChevDown, tint = Nilaya.colors.fg, size = 22.dp, description = "Jump to the latest message") }
        if (unread > 0) com.amolven.homewren.ui.UnreadBadge(unread, Modifier.align(Alignment.TopCenter))
    }
}

/**
 * A conversation: messages newest at the bottom (grouped by sender, day separators, "Seen"), typing, the composer.
 * Reading marks read (§6.5) for what is actually on screen; scrolling up pages back through the history.
 */
@Composable
fun ChatView(chat: ChatBase, device: ChatDevice, nav: Nav, conv: String, jumpTo: String?, back: Boolean = true, noticeOpen: Boolean = false, jumpOpen: Boolean = false) {
    // Chat marks, your bubbles in three tones (the owner's rule): much more discoloured (bubbleOutMuted) when the lock
    // is platform, middleman or compromised, a potential security risk; slightly discoloured (bubbleOutReduced) when
    // it's still Local only or Secure but the chat loses features your server offers (an older server); otherwise the
    // full accent.
    val version by chat.store.version.collectAsState()
    val report = rememberSecurity(chat)
    val entry = remember(version, conv) { chat.store.entry(conv) }
    val level = remember(version, report, conv) { entry?.let { convLockView(it.info, report).level } }
    val colors = com.amolven.nilaya.ui.Nilaya.colors
    val muted = level != null && level != com.amolven.homewren.core.net.ConvLevel.Local && level != com.amolven.homewren.core.net.ConvLevel.Secure
    val reduced = !muted && entry != null &&
        entry.info.missing(chat.store.discovery?.features).isNotEmpty()
    val tinted = when {
        muted -> colors.mutedBubbles()
        reduced -> colors.reducedBubbles()
        else -> colors
    }
    androidx.compose.runtime.CompositionLocalProvider(com.amolven.nilaya.ui.LocalNilayaColors provides tinted) {
        ChatViewBody(chat, device, nav, conv, jumpTo, back, noticeOpen, jumpOpen)
    }
}

@Composable
private fun ChatViewBody(chat: ChatBase, device: ChatDevice, nav: Nav, conv: String, jumpTo: String?, back: Boolean, noticeOpen: Boolean, jumpOpen: Boolean) {
    val store = chat.store
    val version by store.version.collectAsState()
    val entry = remember(version, conv) { store.entry(conv) }
    val session = chat.session
    val scope = rememberCoroutineScope()
    val desktop = LocalDesktop.current
    val canCall = device.canCall()
    // A call may be in progress that this device hasn't heard of (started before the app did).
    LaunchedEffect(conv) { device.checkCall(conv) }

    // While this chat is on screen its notifications are not shown, and the ones there go.
    DisposableEffect(conv, chat.foreground) {
        chat.setOnScreen(if (chat.foreground) conv else null)
        onDispose { chat.setOnScreen(null) }
    }
    LaunchedEffect(conv, entry == null) {
        if (entry == null && store.ready) session?.loadConversation(conv)
    }
    if (entry == null || session == null) {
        Column(Modifier.fillMaxSize()) {
            NAppBar("Conversation", onBack = if (back) { { nav.pop() } } else null)
            if (store.ready) {
                NMeta("Loading this conversation… If it doesn't appear, you may no longer be in it.", modifier = Modifier.padding(16.dp))
            } else {
                NMeta("Loading…", modifier = Modifier.padding(16.dp))
            }
        }
        return
    }

    val use24 = use24Hour()
    val zone = remember { TimeZone.currentSystemDefault() }
    // One day divider per day (§3): the time is on each run's meta line, so the gap labels within a day go.
    val rows = remember(version, conv) {
        var lastDay: kotlinx.datetime.LocalDate? = null
        Timeline.rows(store, entry, zone).filter { r ->
            if (r !is Timeline.Separator) return@filter true
            val day = r.at.toLocalDateTime(zone).date
            (day != lastDay).also { lastDay = day }
        }
    }
    // The unread divider (§4.4): where unread began when the chat opened, and how many; it stays put while reading.
    val unreadMark = remember(conv, rows.isNotEmpty()) {
        val readN = store.myReadN(entry)
        val unread = rows.mapNotNull { (it as? Timeline.MessageRow)?.message }.filter { it.n > readN && !it.deleted && !store.isMe(it.from.addr) }
        unread.firstOrNull()?.id?.let { it to unread.size }
    }
    val group = entry.isGroup
    val owner = remember(version) { store.amOwner(entry) }
    val typingNames = remember(version) { store.typingNames(entry) }
    // What this chat supports (`features`; all when the server doesn't say).
    val canEphemeral = entry.info.has(Feature.Ephemeral)
    // A child's quiet hours (§6.13), and what the account may not do (§6.13, §6.15).
    val hushed = remember(version) { store.hushed(entry) }
    val canFiles = remember(version) { entry.info.has(Feature.Files) && store.mayAttach(entry) }

    // What is being written survives the screen being made again (ComposeMode.Saver says when), all of it: a reply
    // that became an ordinary message, or a disappearing one that became lasting, would be worse than a lost text.
    var text by rememberSaveable(conv) { mutableStateOf(entry.draft) }
    var mode by rememberSaveable(conv, stateSaver = ComposeMode.Saver) { mutableStateOf<ComposeMode?>(null) }
    var attachments by rememberSaveable(
        conv,
        stateSaver = Saver<List<Attachment>, List<String>>({ list -> list.map { it.preview } }, { list -> list.mapNotNull { device.attachment(it) } }),
    ) { mutableStateOf(emptyList<Attachment>()) }
    var ephemeral by rememberSaveable(conv) { mutableStateOf(entry.ephemeralMode) }
    var unreadDismissed by remember(conv) { mutableStateOf(false) }
    var menuFor by remember { mutableStateOf<Message?>(null) }
    var command by remember { mutableStateOf<BotCommand?>(null) }
    var emojiFor by remember { mutableStateOf<Message?>(null) }
    var deleteFor by remember { mutableStateOf<Message?>(null) }
    var viewing by remember { mutableStateOf<Pair<Message, FileRef>?>(null) }
    var viewingVideo by remember { mutableStateOf<Pair<Message, FileRef>?>(null) }
    var highlight by remember { mutableStateOf<String?>(null) }
    var jumpTarget by rememberSaveable(conv) { mutableStateOf(jumpTo) }

    DisposableEffect(conv) {
        onDispose {
            store.entry(conv)?.let {
                it.draft = draftOf(text, mode)
                it.ephemeralMode = ephemeral
            }
            session.stoppedTyping(conv)
        }
    }

    fun toast(msg: String) = NNotices.show(msg)
    fun fail(e: Exception, what: String) {
        if (e is CancellationException) throw e
        toast("$what: ${e.userMessage(chat.saved?.host ?: "the server")}")
    }

    // The list runs bottom-up: index 0 is the newest row.
    val shown = remember(rows, typingNames) { rows.asReversed() }
    val listState = rememberLazyListState()
    val hasTyping = typingNames.isNotEmpty()
    val offset = if (hasTyping) 1 else 0
    val currentShown = rememberUpdatedState(shown)
    val currentOffset = rememberUpdatedState(offset)

    // Follow new messages when already at the bottom. Where the person last scrolled to decides it: when several arrive
    // at once (after sleep, or no network), the list itself is already a few rows up.
    var following by remember(conv) { mutableStateOf(true) }
    var ours by remember(conv) { mutableStateOf(0) } // scrolls of this effect's own, which decide nothing
    LaunchedEffect(conv) {
        snapshotFlow { if (listState.isScrollInProgress && ours == 0) listState.firstVisibleItemIndex <= 2 else null }.collect { if (it != null) following = it }
    }
    LaunchedEffect(rows.lastOrNull()?.key) {
        if (!following && listState.firstVisibleItemIndex > 2) return@LaunchedEffect
        ours++
        try { listState.animateScrollToItem(0) } finally { ours-- }
    }

    // Read what is on screen: the highest n among the visible messages (only while the app is in front).
    LaunchedEffect(conv, chat.foreground) {
        if (!chat.foreground) return@LaunchedEffect
        snapshotFlow {
            val list = currentShown.value
            val skip = currentOffset.value
            listState.layoutInfo.visibleItemsInfo.maxOfOrNull { info ->
                (list.getOrNull(info.index - skip) as? Timeline.MessageRow)?.message?.takeIf { it.persist }?.n ?: 0L
            } ?: 0L
        }.distinctUntilChanged().collect { n -> if (n > 0) session.markRead(conv, n) }
    }

    // Page back when the oldest loaded row comes into view.
    LaunchedEffect(conv) {
        // Keyed by the row count too, so a first page that fits on screen still pages back again.
        snapshotFlow {
            val last = listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0
            val total = listState.layoutInfo.totalItemsCount
            (last >= total - 3) to total
        }.distinctUntilChanged().collect { (nearTop, _) ->
            if (nearTop && entry.hasMore && !entry.loadingOlder) {
                try {
                    session.loadOlder(conv)
                } catch (e: Exception) {
                    if (e is CancellationException) throw e
                }
            }
        }
    }

    // Jump to a message (a quote tapped, a search result): page back until it's loaded, then scroll and highlight.
    LaunchedEffect(jumpTarget) {
        val id = jumpTarget ?: return@LaunchedEffect
        var tries = 0
        while (true) {
            val index = Timeline.rows(store, entry, zone).asReversed().indexOfFirst { (it as? Timeline.MessageRow)?.message?.id == id }
            if (index >= 0) {
                listState.animateScrollToItem(index + offset)
                highlight = id
                delay(1_600)
                highlight = null
                break
            }
            if (!entry.hasMore || tries++ > 20) {
                toast("That message isn't available any more.")
                break
            }
            try {
                session.loadOlder(conv)
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                break
            }
        }
        jumpTarget = null
    }

    val edits = remember(conv, session) { CardEdits(session, ::fail) }
    // What to write besides a message: a new list or poll, or this one later.
    var adding by rememberSaveable(conv) { mutableStateOf<Feature?>(null) }
    val waiting = remember(version, conv) { store.later.filter { it.conv == conv } }
    var laterOpen by remember { mutableStateOf(false) }
    var laterChange by remember { mutableStateOf<Later?>(null) }
    var laterDelete by remember { mutableStateOf<Later?>(null) }
    // Pinned messages may be older than what is loaded (§6.14).
    var pinsOpen by remember { mutableStateOf(false) }
    val pins = remember(version, conv) {
        entry.pinned.map { m ->
            val at = Times.parse(m.ts.recv)?.let { Times.listTime(it, now(), zone, use24 = use24) }.orEmpty()
            PinnedView(m.id, if (store.isMe(m.from.addr)) "You" else store.nameIn(entry, m.from.addr), at, store.preview(m))
        }
    }
    LaunchedEffect(conv, entry.info.pins) {
        if (entry.info.pins.all { entry.message(it) != null }) return@LaunchedEffect
        try {
            session.loadPins(conv)
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // The bar shows the ones that are loaded.
        }
    }
    fun pin(id: String, on: Boolean) {
        scope.launch {
            try {
                session.pin(id, on)
                toast(if (on) "Pinned for everyone here" else "Unpinned")
            } catch (e: Exception) {
                fail(e, if (on) "Couldn't pin" else "Couldn't unpin")
            }
        }
    }

    val bubbles = remember(conv) { HashMap<String, androidx.compose.ui.geometry.Rect>() }
    val handler = object : MessageHandler {
        override fun menu(m: Message) { menuFor = m }
        override fun reply(m: Message) { mode = ComposeMode.Reply(m.id, store.nameIn(entry, m.from.addr), store.preview(m)) }
        override fun react(m: Message, key: String) {
            scope.launch { try { session.toggleReaction(m, key) } catch (e: Exception) { fail(e, "Couldn't react") } }
        }
        override fun jump(id: String) { jumpTarget = id }
        override fun openImage(m: Message, file: FileRef) { viewing = m to file }
        override fun openVideo(m: Message, file: FileRef) {
            scope.launch {
                val fresh = try {
                    withTimeoutOrNull(3_000) { session.refreshMessage(m) }
                    entry.message(m.id)?.files?.firstOrNull { it.id == file.id } ?: file
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    file
                }
                viewingVideo = (entry.message(m.id) ?: m) to fresh
            }
        }
        override fun openFile(file: FileRef) {
            // Signed addresses last some hours, and the chat may have been open for days: a fresh one first (§6.6).
            if (file.url != null) scope.launch {
                fun current() = entry.messages.firstOrNull { m -> m.files.any { it.id == file.id } }
                try {
                    withTimeoutOrNull(3_000) { current()?.let { session.refreshMessage(it) } }
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    // The old one may still do.
                }
                device.openFile(current()?.files?.firstOrNull { it.id == file.id } ?: file)
            }
        }
        override fun refresh(m: Message) {
            if (m.persist) scope.launch { runCatching { session.refreshMessage(m) } }
        }
        override fun callBack(m: Message) {
            device.callBack(conv, m.call?.kind ?: "audio")
        }
        override fun leaveMessage(m: Message) {
            m.call?.let(device::leaveMessage)
        }
        override fun press(m: Message, action: String) {
            scope.launch { try { session.pressButton(m, action) } catch (e: Exception) { fail(e, "Couldn't press it") } }
        }
        override fun placed(id: String, bounds: androidx.compose.ui.geometry.Rect) {
            bubbles[id] = bounds
        }
    }

    fun edit(m: Message) {
        val original = m.body?.text.orEmpty()
        mode = ComposeMode.Edit(m.id, original)
        text = original
        attachments = emptyList()
    }

    fun tooBig(list: List<Attachment>): Boolean {
        val limit = store.discovery?.limits?.uploadBytes
        if (limit == null || limit <= 0) return false
        val big = list.firstOrNull { it.size > limit } ?: return false
        toast("That file is ${Texts.bytes(big.size)}; this server takes up to ${Texts.bytes(limit)}.")
        return true
    }

    fun send() {
        val current = mode
        if (current is ComposeMode.Edit) {
            val m = entry.message(current.id) ?: return
            val newText = text.trim()
            if (newText.isEmpty()) return
            mode = null
            text = ""
            if (newText != current.original) {
                scope.launch { try { session.edit(m, newText) } catch (e: Exception) { fail(e, "Couldn't save the edit") } }
            }
            return
        }
        val list = attachments
        if (tooBig(list)) return
        val replyTo = (current as? ComposeMode.Reply)?.id
        val job = session.send(
            conv, text, replyTo = replyTo, persist = !(ephemeral && canEphemeral),
            uploads = list, previewUris = list.map { it.preview to it.isImage },
        )
        if (job != null) {
            text = ""
            attachments = emptyList()
            mode = null
            unreadDismissed = true
            entry.draft = ""
            session.stoppedTyping(conv)
            scope.launch { listState.scrollToItem(0) }
        }
    }

    // The bottom of the screen (navigation bar, keyboard) is padded by the composer, inside its own surface, so the
    // composer runs to the bottom edge; HomewrenApp pads every other screen's bottom.
    val bottom = WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom)
    Column(modifier = Modifier.fillMaxSize()) {
        val subtitle = remember(version) { entry.networkSubtitle(store) }
        val other = remember(version) { store.avatarMember(entry) }
        // §3 TopAppBar (chat): back, a 40 dp avatar, the name over the lock pill (and the network chip), the actions.
        NAppBar(
            store.title(entry), onBack = if (back) { { nav.pop() } } else null,
            leading = {
                PersonAvatar(
                    store.title(entry), other?.avatarUrl, other?.avatar, size = 40.dp, group = entry.isGroup, key = other?.addr ?: store.title(entry),
                    network = remember(version) { entry.directNetwork(store) }, external = remember(version) { entry.externalCount() },
                    presence = remember(version) { store.presenceOf(entry) },
                )
            },
            subtitle = {
                // Chat marks: "on XMPP · frank@jabber.org", "4 people · on XMPP and Discord too" (no chip), beside the lock
                // pill when both fit, else on the line under it, never cut short.
                @OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
                androidx.compose.foundation.layout.FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(2.dp),
                    itemVerticalAlignment = Alignment.CenterVertically,
                ) {
                    ConvLockPill(chat, entry.info, onLevels = { nav.push(Route.LockLevels) })
                    subtitle?.let { NText(it, style = Nilaya.type.meta, color = Nilaya.colors.muted, maxLines = 1) }
                }
            },
            onTitleClick = { nav.push(Route.Info(conv)) },
        ) {
            device.CallButtons(conv)
            NIconButton(NIcons.More, "Chat info and more", onClick = { nav.push(Route.Info(conv)) })
        }
        LocalCallBar.current()
        StatusBanners(chat)
        if (!entry.info.callsOnly) FeatureNotice(entry, chat::warningsAcknowledged, chat::acknowledgeWarnings, readMoreOpen = noticeOpen, own = store.discovery?.features)
        device.JoinCallBar(conv)
        PinsBar(pins, onClick = { pinsOpen = true })
        BoxWithConstraints(modifier = Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
            val bubbleMax = bubbleMax(maxWidth, desktop)
            val now = now()
            LazyColumn(
                state = listState,
                reverseLayout = true,
                modifier = Modifier.widthIn(max = 840.dp).fillMaxSize(),
                contentPadding = androidx.compose.foundation.layout.PaddingValues(bottom = 8.dp),
            ) {
                if (hasTyping) item(key = "typing") { TypingView(typingNames, group) }
                items(shown, key = { it.key }) { row ->
                    when (row) {
                        is Timeline.Separator -> SeparatorView(Times.day(row.at, now, zone))
                        is Timeline.PendingRow -> PendingView(
                            row, bubbleMax,
                            onRetry = { session.retry(conv, row.pending.txn) },
                            onDiscard = { session.discard(conv, row.pending.txn) },
                        )
                        is Timeline.MessageRow -> Column {
                            if (!unreadDismissed && unreadMark?.first == row.message.id) UnreadDivider(unreadMark.second)
                            MessageView(
                                messageItem(store, entry, row, zone, use24, canCall && store.mayCall(entry), hushed, edits), highlighted = highlight == row.message.id,
                                maxWidth = bubbleMax, handler = handler,
                            )
                        }
                    }
                }
                item(key = "top") { HistoryTop(entry.hasMore, entry.loadingOlder, rows.isEmpty(), ephemeral && canEphemeral, entry.info.callsOnly) }
            }
            // Jump to latest (§4.4): when scrolled up more than a screen, a 40 dp button with the unread count.
            val farUp by remember { derivedStateOf { listState.firstVisibleItemIndex > listState.layoutInfo.visibleItemsInfo.size.coerceAtLeast(1) } }
            if (farUp || jumpOpen) {
                JumpToLatest(entry.unread, Modifier.align(Alignment.BottomEnd).padding(end = 16.dp, bottom = 12.dp)) {
                    scope.launch { listState.animateScrollToItem(0) }
                }
            }
        }
        if (!entry.info.members.any { store.isMe(it.addr) } && entry.info.members.isNotEmpty()) {
            NMeta("You're not a member of this conversation any more.", modifier = Modifier.windowInsetsPadding(bottom).padding(16.dp))
        } else if (entry.info.callsOnly) {
            val net = entry.info.bridges.firstOrNull()?.net
            CallsOnlyBar(remember(version) { store.lines.firstOrNull { !it.own && it.net == net } }, store::personName, Modifier.windowInsetsPadding(bottom))
        } else {
            LaterLine(waiting, onClick = { laterOpen = true })
            InteractionLines(remember(version) { store.interactionsIn(conv) }, { store.nameIn(entry, it) }) { i -> store.dropInteraction(i.key) }
            val quiet = store.myChild.takeIf { hushed }
            if (quiet != null) QuietBar(quiet, Modifier.windowInsetsPadding(bottom)) else device.Composer(ComposerState(
                text = text,
                onText = {
                    text = it
                    if (it.isNotBlank() && mode !is ComposeMode.Edit) session.typing(conv) else if (it.isEmpty()) session.stoppedTyping(conv)
                },
                mode = mode,
                onCancelMode = {
                    if (mode is ComposeMode.Edit) text = ""
                    mode = null
                },
                attachments = attachments,
                onAddAttachments = { picked ->
                    val next = (attachments + picked).take(20)
                    if (attachments.size + picked.size > 20) toast("At most 20 files per message.")
                    attachments = next
                },
                onRemoveAttachment = { idx ->
                    if (idx in attachments.indices) attachments = attachments.filterIndexed { i, _ -> i != idx }
                },
                ephemeral = ephemeral && canEphemeral,
                onEphemeral = { ephemeral = it },
                onSend = ::send,
                canFiles = canFiles,
                canEphemeral = canEphemeral,
                insets = bottom,
                network = remember(version) { if (entry.info.external) entry.networks().let { n -> if (n.size == 1) n[0].net else com.amolven.homewren.core.api.Networks.OTHER } else null },
                networkLabel = remember(version) { if (entry.info.external) entry.networks().singleOrNull()?.label ?: "other networks" else null },
                // All three are stored: not for a message that disappears.
                adds = if (ephemeral && canEphemeral) emptyList() else listOfNotNull(
                    ComposerAdd(NIcons.Checklist, "List", "Everyone adds to it and ticks things off") { adding = Feature.Lists }.takeIf { entry.info.has(Feature.Lists) },
                    ComposerAdd(NIcons.Poll, "Poll", "Ask everyone here to choose") { adding = Feature.Polls }.takeIf { entry.info.has(Feature.Polls) },
                    ComposerAdd(NIcons.Clock, "Send later", "Your server sends it at a time you choose") { if (!tooBig(attachments)) adding = Feature.Later }.takeIf { entry.info.has(Feature.Later) },
                ),
                suggestions = { typed, cursor, set ->
                    Suggestions(
                        typed, cursor, entry.info.members.filter { !store.isMe(it.addr) }, { store.nameIn(entry, it) },
                        // A bot's command is a message of its own: not in place of an edit.
                        load = if (mode is ComposeMode.Edit) null else { -> session.commands(conv) },
                        onCommand = { c ->
                            set("", 0)
                            if (!c.options.isNullOrEmpty()) command = c
                            else scope.launch { try { session.runCommand(conv, Texts.newTxn(), c, JsonObject(emptyMap())) } catch (e: Exception) { fail(e, "Couldn't run /${c.name}") } }
                        }, set = set,
                    )
                },
                conv = conv,
                onEditLast = {
                    // The newest message of mine that can be edited (up arrow in an empty field).
                    entry.messages.lastOrNull { it.persist && !it.deleted && store.isMe(it.from.addr) && !it.body?.text.isNullOrEmpty() }
                        ?.takeIf { entry.info.has(Feature.Edit) }?.let(::edit)
                },
            ))
        }
    }

    command?.let { c ->
        CommandDialog(
            c, store.nameIn(entry, c.bot), entry.info.members.map { it.addr to store.nameIn(entry, it.addr) }, chat.saved?.host ?: "the server", onDismiss = { command = null },
        ) { txn, options -> session.runCommand(conv, txn, c, options) }
    }
    menuFor?.let { m ->
        val fresh = entry.message(m.id) ?: m
        MessageActionsSheet(
            fresh, mine = store.isMe(fresh.from.addr), owner = owner,
            myReactions = fresh.reactions.filterValues { who -> who.any(store::isMe) }.keys,
            onDismiss = { menuFor = null },
            onReact = { key -> menuFor = null; handler.react(fresh, key) },
            onMoreEmoji = { menuFor = null; emojiFor = fresh },
            onReply = {
                menuFor = null
                mode = ComposeMode.Reply(fresh.id, store.nameIn(entry, fresh.from.addr), store.preview(fresh))
            },
            onCopy = {
                menuFor = null
                device.copy(fresh.body?.text.orEmpty())
            },
            onEdit = {
                menuFor = null
                edit(fresh)
            },
            onDelete = { menuFor = null; deleteFor = fresh },
            onPin = { menuFor = null; pin(fresh.id, fresh.id !in entry.info.pins) },
            pinned = fresh.id in entry.info.pins,
            can = MessageCan.of(entry.info, write = !hushed),
            anchor = bubbles[fresh.id],
        )
    }
    val host = chat.saved?.host ?: "the server"
    if (pinsOpen && pins.isEmpty()) pinsOpen = false
    if (pinsOpen) PinsSheet(
        pins, onDismiss = { pinsOpen = false }, onOpen = { pinsOpen = false; jumpTarget = it },
        onUnpin = if (hushed || !entry.info.has(Feature.Pins)) null else { id -> pin(id, false) },
    )
    fun toBottom() = scope.launch { listState.scrollToItem(0) }
    when (adding) {
        Feature.Lists -> NewListDialog(host, onDismiss = { adding = null }) { txn, title, items -> session.sendList(conv, txn, title, items); toBottom() }
        Feature.Polls -> NewPollDialog(host, onDismiss = { adding = null }) { txn, question, options, multiple -> session.sendPoll(conv, txn, question, options, multiple); toBottom() }
        Feature.Later -> {
            val a = attachments.firstOrNull()
            LaterDialog(host, text.trim(), file = a?.let { it.name ?: "Photo" }, onDismiss = { adding = null }) { txn, at, words ->
                session.sendLater(conv, txn, at, words, replyTo = (mode as? ComposeMode.Reply)?.id, upload = a)
                text = ""
                attachments = emptyList()
                mode = null
                entry.draft = ""
                session.stoppedTyping(conv)
            }
        }
        else -> {}
    }
    if (laterOpen && waiting.isEmpty()) laterOpen = false
    if (laterOpen) LaterSheet(
        waiting, onDismiss = { laterOpen = false }, onChange = { laterChange = it }, onDelete = { laterDelete = it },
        onSendNow = { l -> scope.launch { try { session.changeLater(l.id, now()) } catch (e: Exception) { fail(e, "Couldn't send it") } } },
    )
    laterChange?.let { l ->
        LaterDialog(host, l.body?.text.orEmpty(), file = l.files.firstOrNull()?.let { it.name ?: "File" }, at = l.at, onDismiss = { laterChange = null }) { _, at, words ->
            session.changeLater(l.id, at, words.takeIf { it.trim() != l.body?.text.orEmpty() })
        }
    }
    laterDelete?.let { l ->
        ConfirmDialog("Delete this message?", "It won’t be sent.", "Delete", onDismiss = { laterDelete = null }, danger = true) {
            scope.launch {
                try {
                    session.cancelLater(l.id)
                    toast("Deleted. It won’t be sent.")
                } catch (e: Exception) {
                    fail(e, "Couldn't delete")
                }
            }
        }
    }
    emojiFor?.let { m ->
        EmojiDialog(onDismiss = { emojiFor = null }, onPick = { key -> emojiFor = null; handler.react(m, key) })
    }
    deleteFor?.let { m ->
        DeleteDialog(onDismiss = { deleteFor = null }, onConfirm = {
            deleteFor = null
            scope.launch {
                try {
                    session.delete(m)
                } catch (e: Exception) {
                    if (e is HfcpException && e.status == 404) return@launch
                    fail(e, "Couldn't delete")
                }
            }
        })
    }
    viewing?.let { (m, f) ->
        val at = Times.parse(m.ts.recv)
        device.ImageViewer(
            f, onDismiss = { viewing = null },
            title = if (store.isMe(m.from.addr)) "You" else store.nameIn(entry, m.from.addr),
            subtitle = at?.let { Times.day(it, now(), zone) + ", " + Times.time(it, zone, use24 = use24) },
            caption = m.body?.text,
            onReply = if (m.persist) { {
                viewing = null
                mode = ComposeMode.Reply(m.id, store.nameIn(entry, m.from.addr), store.preview(m))
            } } else null,
            onReact = if (entry.info.has(Feature.Reactions)) { { viewing = null; emojiFor = m } } else null,
        )
    }
    viewingVideo?.let { (m, f) ->
        val at = Times.parse(m.ts.recv)
        device.VideoViewer(
            f, onDismiss = { viewingVideo = null },
            title = if (store.isMe(m.from.addr)) "You" else store.nameIn(entry, m.from.addr),
            subtitle = at?.let { Times.day(it, now(), zone) + ", " + Times.time(it, zone, use24 = use24) },
            caption = m.body?.text,
            onReply = if (m.persist) { {
                viewingVideo = null
                mode = ComposeMode.Reply(m.id, store.nameIn(entry, m.from.addr), store.preview(m))
            } } else null,
            onReact = if (entry.info.has(Feature.Reactions)) { { viewingVideo = null; emojiFor = m } } else null,
        )
    }
}

private fun messageItem(
    store: ChatStore, e: com.amolven.homewren.core.state.Entry, row: Timeline.MessageRow, zone: TimeZone, use24: Boolean, canCall: Boolean, hushed: Boolean,
    edits: CardEdits,
): MessageItem {
    val m = row.message
    val member = store.memberOf(e, m.from.addr)
    val quote = m.replyTo?.let { id ->
        when (val q = store.quote(e, id)) {
            is ChatStore.Quote.Loaded -> QuoteView(
                store.nameIn(e, q.message.from.addr),
                if (q.message.deleted) "Message deleted" else store.preview(q.message),
                available = !q.message.deleted,
            )
            ChatStore.Quote.Loading -> QuoteView(null, "Loading…", available = false)
            ChatStore.Quote.Missing -> QuoteView(null, "Message unavailable", available = false)
        }
    }
    val at = if (m.persist) Times.parse(m.ts.recv) else Instant.fromEpochMilliseconds(store.arrivedAt(e, m))
    val mine = store.isMe(m.from.addr)
    return MessageItem(
        row = row,
        senderName = store.nameIn(e, m.from.addr),
        avatarUrl = if (mine) store.me?.avatarUrl ?: member?.avatarUrl else member?.avatarUrl,
        avatarId = if (mine) store.me?.avatar ?: member?.avatar else member?.avatar,
        quote = quote,
        myReactions = m.reactions.filterValues { who -> who.any(store::isMe) }.keys,
        time = at?.let { Times.time(it, zone, use24 = use24) }.orEmpty(),
        group = e.isGroup,
        callLine = if (m.isCall) Calls.line(m, store::isMe, store::personName) else null,
        canCallBack = m.isCall && canCall && !m.deleted && e.info.has(Feature.Calls),
        canLeaveMessage = m.isCall && canCall && com.amolven.homewren.core.calls.Voicemails.offers(e, m, store::isMe),
        canReact = !hushed && e.info.has(Feature.Reactions),
        card = if (!m.isCard) null else CardView(
            edits, store.me?.addr.orEmpty(), store::isMe,
            voter = { a -> store.memberOf(e, a).let { Voter(if (store.isMe(a)) "You" else store.nameIn(e, a), it?.displayName ?: a, it?.avatarUrl, it?.avatar) } },
            canClose = store.isMe(m.from.addr) || store.amOwner(e),
            active = !hushed && e.info.members.any { store.isMe(it.addr) } && e.info.has(if (m.poll != null) Feature.Polls else Feature.Lists),
        ),
        used = m.interaction?.command?.let { "${if (store.isMe(m.interaction!!.by)) "You" else store.nameIn(e, m.interaction!!.by)} used /$it" },
        pressed = store.interactions.firstOrNull { it.message == m.id && it.state != Interaction.State.Silent }?.action,
        canPress = !hushed && e.info.members.any { store.isMe(it.addr) },
        nameTag = if (e.isGroup && e.info.external) member?.let { e.info.memberNetwork(it) }?.let { Networks.label(it) } else null,
        network = if (e.info.external && !store.isMe(m.from.addr)) member?.let { e.info.memberNetwork(it) } else null,
    )
}

/** The top of the history: loading, the beginning, or (for an empty chat) a hint. */
@Composable
private fun HistoryTop(hasMore: Boolean, loading: Boolean, empty: Boolean, ephemeral: Boolean, callsOnly: Boolean = false) {
    Box(modifier = Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) {
        when {
            loading || hasMore -> NMeta("Loading earlier messages…")
            empty -> NMeta(
                if (ephemeral) "Disappearing messages aren't saved anywhere: they show only on devices that are connected now."
                else if (callsOnly) "No calls yet."
                else "No messages yet. Say hello.",
            )
            else -> NMeta("This is the beginning of the conversation.")
        }
    }
}
