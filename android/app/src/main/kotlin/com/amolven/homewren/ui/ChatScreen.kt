package com.amolven.homewren.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.net.Uri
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
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.amolven.homewren.calls.CallActivity
import com.amolven.homewren.calls.CallGrants
import com.amolven.homewren.calls.CallManager
import com.amolven.homewren.calls.rememberCallPermissions
import com.amolven.homewren.core.api.Call
import com.amolven.homewren.core.api.Feature
import com.amolven.homewren.core.api.FileRef
import com.amolven.homewren.core.api.HfcpException
import com.amolven.homewren.core.api.Message
import com.amolven.homewren.core.api.Networks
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
import com.amolven.homewren.session.Chat
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NButton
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
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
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

/** Voice and video call buttons in the chat's bar, when the server offers calls and someone else is in the chat. */
@Composable
fun CallButtons(chat: Chat, conv: String, starter: CallStarter) {
    val store = chat.store
    val e = store.entry(conv) ?: return
    if (!chat.callManager.available() || store.others(e).isEmpty() || !e.info.has(Feature.Calls) || !store.mayCall(e)) return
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
        val recorded = com.amolven.homewren.core.calls.Recordings.before(call, chat.store::isMe, chat.store::personName)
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

/** The phone's part of the chat screen ([ChatView]). */
private class PhoneChat(private val chat: Chat, private val context: Context, private val starter: CallStarter) : ChatDevice {
    override fun openFile(file: FileRef) {
        chat.openFile(file)
    }

    override fun attachment(preview: String): Attachment? =
        runCatching { UriUpload(context, Uri.parse(preview)).takeIf { it.size >= 0 || it.name != null } }.getOrNull()

    override fun copy(text: String) {
        context.getSystemService(ClipboardManager::class.java)?.setPrimaryClip(ClipData.newPlainText("Message", text))
    }

    @Composable override fun Composer(state: ComposerState) = PhoneComposer(state)

    @Composable override fun ImageViewer(
        f: FileRef, onDismiss: () -> Unit, title: String?, subtitle: String?, caption: String?, onReply: (() -> Unit)?, onReact: (() -> Unit)?,
    ) = com.amolven.homewren.ui.ImageViewer(f, onDismiss, title, subtitle, caption, onReply, onReact)

    @Composable override fun VideoViewer(
        f: FileRef, onDismiss: () -> Unit, title: String?, subtitle: String?, caption: String?, onReply: (() -> Unit)?, onReact: (() -> Unit)?,
    ) = com.amolven.homewren.ui.VideoViewer(f, onDismiss, title, subtitle, caption, onReply, onReact)

    @Composable override fun canCall(): Boolean {
        val state by chat.callManager.state.collectAsState()
        return chat.callManager.available() && !state.active
    }

    override fun checkCall(conv: String) = chat.callManager.check(conv)
    override fun callBack(conv: String, kind: String) = starter.start(conv, kind)
    override fun leaveMessage(call: Call) = starter.leaveMessage(call)
    @Composable override fun CallButtons(conv: String) = CallButtons(chat, conv, starter)
    @Composable override fun JoinCallBar(conv: String) = JoinCallBar(chat, conv, starter)
}

/** A conversation: the shared [ChatView] with the phone's pickers, clipboard and calls. */
@Composable
fun ChatScreen(chat: Chat, nav: Nav, conv: String, jumpTo: String?, noticeOpen: Boolean = false, jumpOpen: Boolean = false) {
    val context = LocalContext.current
    val starter = rememberCallStarter(chat)
    val device = remember(chat, context, starter) { PhoneChat(chat, context, starter) }
    ChatView(chat, device, nav, conv, jumpTo, noticeOpen = noticeOpen, jumpOpen = jumpOpen)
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
    val files = remember(context) { com.amolven.homewren.session.Chat.get(context).files }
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
                    scope.launch { files.open(f) }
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

/**
 * Full-screen in-app video viewer: fetches the video over the app's checked client into private cache,
 * plays it with Android's VideoView + MediaController, and offers Reply, React, Share, and Save.
 */
@Composable
fun VideoViewer(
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
    val files = remember(context) { com.amolven.homewren.session.Chat.get(context).files }
    var localFile by remember(f.id) { mutableStateOf<java.io.File?>(null) }
    var error by remember(f.id) { mutableStateOf<String?>(null) }
    LaunchedEffect(f.id, f.url) {
        error = null
        try {
            localFile = files.fetch(f)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = "Couldn't load the video."
        }
    }
    val white = androidx.compose.ui.graphics.Color.White
    val scrim = androidx.compose.ui.graphics.Color(0x99000000)
    FullScreen(onDismiss) {
        Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            val ready = localFile
            if (ready != null) {
                androidx.compose.ui.viewinterop.AndroidView(
                    factory = { ctx ->
                        android.widget.VideoView(ctx).apply {
                            val mc = android.widget.MediaController(ctx)
                            mc.setAnchorView(this)
                            setMediaController(mc)
                            setVideoPath(ready.absolutePath)
                            setOnPreparedListener { mp ->
                                mp.isLooping = false
                                start()
                            }
                        }
                    },
                    modifier = Modifier.fillMaxSize(),
                )
            } else if (error != null) {
                NText(error!!, style = Nilaya.type.bodyLarge, color = white)
            } else {
                NText("Loading video…", style = Nilaya.type.bodyLarge, color = white.copy(alpha = 0.85f))
            }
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
                    scope.launch { files.open(f) }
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
                        val saved = saveVideo(context, f)
                        NNotices.show(if (saved) "Saved to Movies/Chat." else "Couldn't save the video.")
                    }
                }
            }
        }
    }
}

private suspend fun saveVideo(context: android.content.Context, f: FileRef): Boolean = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
    val url = f.url ?: return@withContext false
    runCatching {
        val resolver = context.contentResolver
        val values = android.content.ContentValues().apply {
            put(android.provider.MediaStore.MediaColumns.DISPLAY_NAME, f.name ?: "${f.id}.mp4")
            put(android.provider.MediaStore.MediaColumns.MIME_TYPE, f.mime ?: "video/mp4")
            put(android.provider.MediaStore.MediaColumns.RELATIVE_PATH, android.os.Environment.DIRECTORY_MOVIES + "/Chat")
            put(android.provider.MediaStore.MediaColumns.IS_PENDING, 1)
        }
        val item = resolver.insert(android.provider.MediaStore.Video.Media.getContentUri(android.provider.MediaStore.VOLUME_EXTERNAL_PRIMARY), values)
            ?: return@runCatching false
        try {
            com.amolven.homewren.session.Reach.files.newCall(okhttp3.Request.Builder().url(url).build()).execute().use { r ->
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
            com.amolven.homewren.session.Reach.files.newCall(okhttp3.Request.Builder().url(url).build()).execute().use { r ->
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
