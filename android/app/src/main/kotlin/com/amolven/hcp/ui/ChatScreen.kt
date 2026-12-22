package com.amolven.hcp.ui

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.net.Uri
import com.amolven.nilaya.ui.NNotices
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import com.amolven.hcp.ui.externalCount
import com.amolven.hcp.ui.directNetwork
import com.amolven.hcp.ui.networkSubtitle
import com.amolven.hcp.ui.convLockView
import com.amolven.hcp.ui.rememberSecurity
import com.amolven.hcp.core.api.missing
import com.amolven.nilaya.ui.mutedBubbles
import com.amolven.nilaya.ui.reducedBubbles
import androidx.compose.foundation.shape.RoundedCornerShape
import com.amolven.hcp.ui.SeparatorView
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.layout.size
import androidx.compose.ui.semantics.Role
import androidx.compose.foundation.clickable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.ui.draw.shadow
import androidx.compose.runtime.derivedStateOf
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import android.content.Context
import com.amolven.hcp.calls.CallActivity
import com.amolven.hcp.calls.CallGrants
import com.amolven.hcp.calls.CallManager
import com.amolven.hcp.calls.rememberCallPermissions
import com.amolven.hcp.core.api.Call
import com.amolven.hcp.core.api.FileRef
import com.amolven.hcp.core.calls.Calls
import com.amolven.hcp.core.api.HcpException
import com.amolven.hcp.core.api.Message
import com.amolven.hcp.core.api.userMessage
import com.amolven.hcp.core.state.ChatStore
import com.amolven.hcp.core.state.Timeline
import com.amolven.hcp.core.state.networks
import com.amolven.hcp.core.text.Texts
import com.amolven.hcp.core.text.Times
import com.amolven.hcp.session.Chat
import com.amolven.nilaya.ui.Nilaya
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NIcon
import androidx.compose.foundation.background
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import com.amolven.hcp.core.api.Feature
import com.amolven.hcp.core.api.Networks
import com.amolven.hcp.core.api.external
import com.amolven.hcp.core.api.has
import com.amolven.hcp.core.api.memberNetwork
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import com.amolven.hcp.core.text.now
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone
import kotlinx.datetime.toLocalDateTime

/** Starts a call (asking for the microphone and camera first) and opens the call screen. */
class CallStarter(internal val chat: Chat, private val context: Context, private val ask: (Boolean, (CallGrants) -> Unit) -> Unit) {
    /** [line]: which line a call through a bridge goes over; null takes the one used last in that chat (§10.11). */
    fun start(conv: String, kind: String, line: String? = null) {
        val video = kind == "video"
        ask(video) { g ->
            chat.callManager.start(conv, if (video && !g.camera) "audio" else kind, line)
            context.startActivity(CallActivity.intent(context))
        }
    }

    internal fun withMicrophone(then: () -> Unit) = ask(false) { then() }

    fun join(call: Call) {
        ask(call.video) { g ->
            chat.callManager.join(call, video = call.video && g.camera)
            context.startActivity(CallActivity.intent(context))
        }
    }
}

/** Records a message for the person who didn't answer [call] (§6.9). */
fun CallStarter.leaveMessage(call: Call) = withMicrophone { chat.voicemail.begin(call) }

@Composable
fun rememberCallStarter(chat: Chat): CallStarter {
    val context = LocalContext.current
    val ask = rememberCallPermissions()
    return remember(ask) { CallStarter(chat, context, ask) }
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
        if (unread > 0) com.amolven.hcp.ui.UnreadBadge(unread, Modifier.align(Alignment.TopCenter))
    }
}

/** Voice and video call buttons in the chat's bar, when the server offers calls and someone else is in the chat. */
@Composable
fun CallButtons(chat: Chat, conv: String, starter: CallStarter) {
    val store = chat.store
    val e = store.entry(conv) ?: return
    if (!chat.callManager.available() || store.others(e).isEmpty() || !e.info.has(Feature.Calls)) return
    val busy = chat.callManager.state.collectAsState().value.active
    // Through a bridge (§10.11): voice only, and with several lines a choice of which one.
    val net = e.info.bridges.firstOrNull()?.net
    if (net != null) {
        val lines = store.lines.filter { it.net == net }
        if (e.info.callsOnly && lines.isEmpty()) return
        var choosing by remember { mutableStateOf(false) }
        NIconButton(NIcons.Phone, "Call", onClick = { if (lines.size > 1) choosing = true else starter.start(conv, "audio") }, enabled = !busy)
        if (choosing) LinePicker(lines, store::personName, onDismiss = { choosing = false }) { l ->
            choosing = false
            starter.start(conv, "audio", l.id)
        }
        return
    }
    NIconButton(NIcons.Phone, "Voice call", onClick = { starter.start(conv, "audio") }, enabled = !busy)
    NIconButton(NIcons.Video, "Video call", onClick = { starter.start(conv, "video") }, enabled = !busy)
}

/** "Voice call in progress · Join" when the chat has a call this device isn't in. */
@Composable
private fun JoinCallBar(chat: Chat, conv: String, starter: CallStarter) {
    val version by chat.store.version.collectAsState()
    val cs by chat.callManager.state.collectAsState()
    val call = remember(version, conv) { chat.store.call(conv) } ?: return
    if (cs.active && cs.call?.id == call.id) return
    if (cs.phase == CallManager.Phase.Incoming && cs.call?.id == call.id) return
    val c = Nilaya.colors
    val who = call.participants.size
    Row(
        modifier = Modifier.fillMaxWidth().background(c.accentSoft).padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        NIcon(if (call.video) NIcons.Video else NIcons.Phone, tint = c.accent)
        val recorded = com.amolven.hcp.core.calls.Recordings.before(call, chat.store::isMe, chat.store::personName)
        Column(modifier = Modifier.weight(1f)) {
        NText(
            if (call.voicemail) "Leaving a voicemail…"
            else if (call.bridged) "Phone call" + if (call.ringing) " · ringing" else ""
            else (if (call.video) "Video call" else "Voice call") + if (who > 0) " · $who in the call" else " · ringing",
            maxLines = 1,
        )
        recorded?.let { NText("● $it", style = Nilaya.type.meta, color = c.danger, maxLines = 2) }
        }
        NButton(if (call.voicemail) "Pick up" else "Join", onClick = { starter.join(call) }, enabled = !cs.active)
    }
}

/**
 * A conversation: messages newest at the bottom (grouped by sender, day separators, "Seen"), typing, the composer.
 * Reading marks read (§6.5) for what is actually on screen; scrolling up pages back through the history.
 */
@Composable
fun ChatScreen(chat: Chat, nav: Nav, conv: String, jumpTo: String?, noticeOpen: Boolean = false, jumpOpen: Boolean = false) {
    // Chat marks, your bubbles in three tones (the owner's rule): much more discoloured (bubbleOutMuted) when the lock
    // is platform, middleman or compromised, a potential security risk; slightly discoloured (bubbleOutReduced) when
    // it's still Local only or Secure but the chat loses features your server offers (an older server); otherwise the
    // full accent.
    val version by chat.store.version.collectAsState()
    val report = rememberSecurity(chat)
    val entry = remember(version, conv) { chat.store.entry(conv) }
    val level = remember(version, report, conv) { entry?.let { convLockView(it.info, report).level } }
    val colors = com.amolven.nilaya.ui.Nilaya.colors
    val muted = level != null && level != com.amolven.hcp.core.net.ConvLevel.Local && level != com.amolven.hcp.core.net.ConvLevel.Secure
    val reduced = !muted && entry != null &&
        entry.info.missing(chat.store.discovery?.features).isNotEmpty()
    val tinted = when {
        muted -> colors.mutedBubbles()
        reduced -> colors.reducedBubbles()
        else -> colors
    }
    androidx.compose.runtime.CompositionLocalProvider(com.amolven.nilaya.ui.LocalNilayaColors provides tinted) {
        ChatScreenBody(chat, nav, conv, jumpTo, noticeOpen, jumpOpen)
    }
}

@Composable
private fun ChatScreenBody(chat: Chat, nav: Nav, conv: String, jumpTo: String?, noticeOpen: Boolean, jumpOpen: Boolean) {
    val store = chat.store
    val version by store.version.collectAsState()
    val entry = remember(version, conv) { store.entry(conv) }
    val session = chat.session
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val starter = rememberCallStarter(chat)
    val callState by chat.callManager.state.collectAsState()
    val canCall = chat.callManager.available() && !callState.active
    // A call may be in progress that this device hasn't heard of (started before the app did).
    LaunchedEffect(conv) { chat.callManager.check(conv) }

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
            NAppBar("Conversation", onBack = { nav.pop() })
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
    val canFiles = entry.info.has(Feature.Files)

    var text by remember(conv) { mutableStateOf(entry.draft) }
    var mode by remember(conv) { mutableStateOf<ComposeMode?>(null) }
    var attachment by remember(conv) { mutableStateOf<UriUpload?>(null) }
    var ephemeral by remember(conv) { mutableStateOf(entry.ephemeralMode) }
    var menuFor by remember { mutableStateOf<Message?>(null) }
    var emojiFor by remember { mutableStateOf<Message?>(null) }
    var deleteFor by remember { mutableStateOf<Message?>(null) }
    var viewing by remember { mutableStateOf<Pair<Message, FileRef>?>(null) }
    var highlight by remember { mutableStateOf<String?>(null) }
    var jumpTarget by remember(conv) { mutableStateOf(jumpTo) }

    DisposableEffect(conv) {
        onDispose {
            store.entry(conv)?.let {
                it.draft = text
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

    // Follow new messages when already at the bottom.
    LaunchedEffect(rows.lastOrNull()?.key) {
        if (listState.firstVisibleItemIndex <= 2) listState.animateScrollToItem(0)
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

    val bubbles = remember(conv) { HashMap<String, androidx.compose.ui.geometry.Rect>() }
    val handler = object : MessageHandler {
        override fun menu(m: Message) { menuFor = m }
        override fun react(m: Message, key: String) {
            scope.launch { try { session.toggleReaction(m, key) } catch (e: Exception) { fail(e, "Couldn't react") } }
        }
        override fun jump(id: String) { jumpTarget = id }
        override fun openImage(m: Message, file: FileRef) { viewing = m to file }
        override fun openFile(file: FileRef) {
            val url = file.url ?: return
            try {
                context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
            } catch (_: ActivityNotFoundException) {
                toast("No app on this phone can open that file.")
            }
        }
        override fun refresh(m: Message) {
            if (m.persist) scope.launch { runCatching { session.refreshMessage(m) } }
        }
        override fun callBack(m: Message) {
            starter.start(conv, m.call?.kind ?: "audio")
        }
        override fun leaveMessage(m: Message) {
            m.call?.let(starter::leaveMessage)
        }
        override fun placed(id: String, bounds: androidx.compose.ui.geometry.Rect) {
            bubbles[id] = bounds
        }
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
        val a = attachment
        val limit = store.discovery?.limits?.uploadBytes
        if (a != null && limit != null && limit > 0 && a.size > limit) {
            toast("That file is ${Texts.bytes(a.size)}; this server takes up to ${Texts.bytes(limit)}.")
            return
        }
        val replyTo = (current as? ComposeMode.Reply)?.id
        val job = session.send(
            conv, text, replyTo = replyTo, persist = !(ephemeral && canEphemeral),
            upload = a, previewUri = a?.uri?.toString(), previewIsImage = a?.isImage == true,
        )
        if (job != null) {
            text = ""
            attachment = null
            mode = null
            entry.draft = ""
            session.stoppedTyping(conv)
            scope.launch { listState.scrollToItem(0) }
        }
    }

    // The bottom of the screen (navigation bar, keyboard) is padded by the composer, inside its own surface, so the
    // composer runs to the bottom edge; HcpApp pads every other screen's bottom.
    val bottom = WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom)
    Column(modifier = Modifier.fillMaxSize()) {
        val subtitle = remember(version) { entry.networkSubtitle(store) }
        val other = remember(version) { store.avatarMember(entry) }
        // §3 TopAppBar (chat): back, a 40 dp avatar, the name over the lock pill (and the network chip), the actions.
        NAppBar(
            store.title(entry), onBack = { nav.pop() },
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
            CallButtons(chat, conv, starter)
            NIconButton(NIcons.More, "Chat info and more", onClick = { nav.push(Route.Info(conv)) })
        }
        LocalCallBar.current()
        StatusBanners(chat)
        if (!entry.info.callsOnly) FeatureNotice(entry, chat::warningsAcknowledged, chat::acknowledgeWarnings, readMoreOpen = noticeOpen, own = store.discovery?.features)
        JoinCallBar(chat, conv, starter)
        BoxWithConstraints(modifier = Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
            val bubbleMax = bubbleMax(maxWidth)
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
                            if (unreadMark?.first == row.message.id) SeparatorView("${unreadMark.second} unread")
                            MessageView(
                                messageItem(store, entry, row, zone, use24, canCall), highlighted = highlight == row.message.id,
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
            Composer(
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
                attachment = attachment,
                onAttach = { attachment = it },
                ephemeral = ephemeral && canEphemeral,
                onEphemeral = { ephemeral = it },
                onSend = ::send,
                canFiles = canFiles,
                canEphemeral = canEphemeral,
                insets = bottom,
                network = remember(version) { if (entry.info.external) entry.networks().let { n -> if (n.size == 1) n[0].net else com.amolven.hcp.core.api.Networks.OTHER } else null },
                networkLabel = remember(version) { if (entry.info.external) entry.networks().singleOrNull()?.label ?: "other networks" else null },
            )
        }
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
                context.getSystemService(ClipboardManager::class.java)?.setPrimaryClip(ClipData.newPlainText("Message", fresh.body?.text.orEmpty()))
            },
            onEdit = {
                menuFor = null
                val original = fresh.body?.text.orEmpty()
                mode = ComposeMode.Edit(fresh.id, original)
                text = original
                attachment = null
            },
            onDelete = { menuFor = null; deleteFor = fresh },
            can = MessageCan.of(entry.info),
            anchor = bubbles[fresh.id],
        )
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
                    if (e is HcpException && e.status == 404) return@launch
                    fail(e, "Couldn't delete")
                }
            }
        })
    }
    viewing?.let { (m, f) ->
        val at = Times.parse(m.ts.recv)
        ImageViewer(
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
}

private fun messageItem(
    store: ChatStore, e: com.amolven.hcp.core.state.Entry, row: Timeline.MessageRow, zone: TimeZone, use24: Boolean, canCall: Boolean,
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
    return MessageItem(
        row = row,
        senderName = store.nameIn(e, m.from.addr),
        avatarUrl = member?.avatarUrl,
        avatarId = member?.avatar,
        quote = quote,
        myReactions = m.reactions.filterValues { who -> who.any(store::isMe) }.keys,
        time = at?.let { Times.time(it, zone, use24 = use24) }.orEmpty(),
        group = e.isGroup,
        callLine = if (m.isCall) Calls.line(m, store::isMe, store::personName) else null,
        canCallBack = m.isCall && canCall && !m.deleted && e.info.has(Feature.Calls),
        canLeaveMessage = m.isCall && canCall && com.amolven.hcp.core.calls.Voicemails.offers(e, m, store::isMe),
        canReact = e.info.has(Feature.Reactions),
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

/**
 * A photo, full size and zoomable (pinch, double-tap), always on black (§4.10 mo-photo): who sent it and when at the
 * top, the caption and Reply, React and Save to phone at the bottom.
 */
@Composable
fun ImageViewer(
    f: FileRef,
    onDismiss: () -> Unit,
    title: String? = null,
    subtitle: String? = null,
    caption: String? = null,
    onReply: (() -> Unit)? = null,
    onReact: (() -> Unit)? = null,
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val url = f.url ?: f.thumb
    val white = androidx.compose.ui.graphics.Color.White
    val scrim = androidx.compose.ui.graphics.Color(0x99000000)
    FullScreen(onDismiss) {
        if (url != null) {
            me.saket.telephoto.zoomable.coil3.ZoomableAsyncImage(
                model = remember(url) { imageRequest(context, url, "${f.id}:${if (f.url != null) "full" else "thumb"}") },
                contentDescription = caption ?: f.name ?: "Photo",
                modifier = Modifier.fillMaxSize(),
                onClick = null,
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth().background(scrim).windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
                .padding(horizontal = 4.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            NIconButton(NIcons.Back, "Close", onClick = onDismiss, style = com.amolven.nilaya.ui.NIconButtonStyle.OverPhoto)
            Column(modifier = Modifier.weight(1f)) {
                NText(title ?: f.name.orEmpty(), style = Nilaya.type.bodyLargeStrong, color = white, maxLines = 1)
                subtitle?.let { NText(it, style = Nilaya.type.meta, color = white.copy(alpha = 0.8f), maxLines = 1) }
            }
            if (f.url != null) {
                NIconButton(NIcons.Share, "Open in another app", style = com.amolven.nilaya.ui.NIconButtonStyle.OverPhoto, onClick = {
                    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(f.url))) }
                })
            }
        }
        Column(
            modifier = Modifier.align(Alignment.BottomCenter).fillMaxWidth().background(scrim)
                .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal)),
        ) {
            caption?.takeIf { it.isNotBlank() }?.let {
                NText(it, style = Nilaya.type.bodyLarge, color = white, maxLines = 4, modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 12.dp))
            }
            Row(modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp), horizontalArrangement = Arrangement.SpaceEvenly) {
                onReply?.let { PhotoAction(NIcons.Reply, "Reply", it) }
                onReact?.let { PhotoAction(NIcons.Smile, "React", it) }
                if (f.url != null) PhotoAction(NIcons.Download, "Save to phone") {
                    scope.launch {
                        val saved = savePhoto(context, f)
                        NNotices.show(if (saved) "Saved to Pictures/Chat." else "Couldn't save the photo.")
                    }
                }
            }
        }
    }
}

@Composable
private fun PhotoAction(icon: NIcons, label: String, onClick: () -> Unit) {
    Column(
        modifier = Modifier.widthIn(min = 72.dp).clip(RoundedCornerShape(12.dp)).clickable(role = Role.Button, onClick = onClick).padding(vertical = 6.dp, horizontal = 8.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        NIcon(icon, tint = androidx.compose.ui.graphics.Color.White, size = 22.dp)
        NText(label, style = Nilaya.type.meta, color = androidx.compose.ui.graphics.Color.White, maxLines = 1)
    }
}

/**
 * Saves a photo into the phone's own Pictures/Chat through MediaStore: no storage permission (the app needs
 * Android 10 or later). The file comes from the server's signed URL over the app's one allowlisted client.
 */
private suspend fun savePhoto(context: android.content.Context, f: FileRef): Boolean = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
    val url = f.url ?: return@withContext false
    runCatching {
        val resolver = context.contentResolver
        val values = android.content.ContentValues().apply {
            put(android.provider.MediaStore.MediaColumns.DISPLAY_NAME, f.name ?: "${f.id}.jpg")
            put(android.provider.MediaStore.MediaColumns.MIME_TYPE, f.mime)
            put(android.provider.MediaStore.MediaColumns.RELATIVE_PATH, android.os.Environment.DIRECTORY_PICTURES + "/Chat")
            put(android.provider.MediaStore.MediaColumns.IS_PENDING, 1)
        }
        val item = resolver.insert(android.provider.MediaStore.Images.Media.getContentUri(android.provider.MediaStore.VOLUME_EXTERNAL_PRIMARY), values)
            ?: return@runCatching false
        try {
            com.amolven.hcp.session.Reach.files.newCall(okhttp3.Request.Builder().url(url).build()).execute().use { r ->
                if (!r.isSuccessful) error("HTTP ${r.code}")
                resolver.openOutputStream(item)?.use { out -> r.body!!.byteStream().copyTo(out) } ?: error("no stream")
            }
            resolver.update(item, android.content.ContentValues().apply { put(android.provider.MediaStore.MediaColumns.IS_PENDING, 0) }, null, null)
            true
        } catch (e: Exception) {
            resolver.delete(item, null, null)
            throw e
        }
    }.getOrDefault(false)
}
