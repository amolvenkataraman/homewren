package com.amolven.homewren.ui

import android.Manifest
import android.annotation.SuppressLint
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.size
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.amolven.homewren.calls.CallActivity
import com.amolven.homewren.calls.CallManager
import com.amolven.homewren.core.calls.Calls
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NText
import kotlinx.coroutines.delay
import android.os.Build
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.saveable.listSaver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.snapshots.SnapshotStateList
import androidx.compose.ui.Modifier
import com.amolven.homewren.session.Chat
import com.amolven.nilaya.ui.Nilaya
import com.amolven.nilaya.ui.NilayaTheme

/**
 * The app, inside [AppFrame] (see [showApp]): the sign-in screen until someone is signed in, then the screens. Every
 * screen sits inside the system bars, the display cutout and the keyboard, padded once (insets padding consumes what
 * it pads, so nothing inside pads it again): the top and sides here; the bottom (navigation bar and keyboard) here
 * too for every screen but a chat, whose composer pads it inside its own surface and so runs to the bottom edge.
 */
@Composable
fun HomewrenApp(chat: Chat, openConv: MutableState<String?>) {
    Box(modifier = Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))) {
        val refusal = chat.refusal
        val bottom = Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom))
        when {
            chat.saved == null -> Box(bottom) { SignInScreen(chat) }
            refusal != null -> Box(bottom) { RefusedScreen(chat, refusal, onSignOut = { chat.signOut() }) }
            else -> SignedIn(chat, openConv)
        }
    }
}

@Composable
private fun SignedIn(chat: Chat, openConv: MutableState<String?>) {
    val stack = rememberSaveable(saver = listSaver(save = { it.toList() }, restore = { mutableStateListOf(*it.toTypedArray()) })) {
        mutableStateListOf(Route.Conversations.encode())
    }
    val nav = Nav(stack)
    LaunchedEffect(openConv.value) {
        openConv.value?.let { nav.openChat(it) }
        openConv.value = null
    }
    AskForNotifications(chat)
    VoicemailDialog(chat)
    chat.saved?.let { ThirdPartyWarningOnce(chat, it.origin) }
    BackHandler(enabled = stack.size > 1) { nav.pop() }

    Column(modifier = Modifier.fillMaxSize()) {
        FullScreenIntentPrompt(chat)
        QuietCallBanner(chat)
        val top = nav.top
        val bottom = if (top is Route.ChatRoute) Modifier else Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom))
        val callBar: @Composable () -> Unit = remember(chat) { { CallBar(chat) } }
        Box(modifier = Modifier.weight(1f).then(bottom)) {
        androidx.compose.runtime.CompositionLocalProvider(LocalCallBar provides callBar, LocalVoicePlayer provides chat.voicePlayer) {
        when (val r = top) {
            Route.Conversations -> ConversationsScreen(chat, nav)
            is Route.ChatRoute -> ChatScreen(chat, nav, r.conv, r.jumpTo)
            is Route.Info -> {
                val starter = rememberCallStarter(chat)
                val canCall = chat.callManager.available() && chat.store.entry(r.conv)?.let { chat.store.others(it).isNotEmpty() && chat.store.mayCall(it) } == true
                InfoScreen(chat, nav, r.conv, onCall = if (canCall) { kind -> starter.start(r.conv, kind) } else null)
            }
            is Route.AddMember -> PeopleScreen(chat, nav, addTo = r.conv)
            Route.Search -> SearchScreen(chat, nav)
            Route.NewChat -> PeopleScreen(chat, nav, addTo = null)
            Route.Account -> AccountScreen(chat, nav)
            Route.Requests -> AccountScreen(chat, nav, start = "requests")
            Route.Approvals -> AccountScreen(chat, nav, start = "approvals")
            Route.MyRules -> AccountScreen(chat, nav, start = "rules")
            Route.LockLevels -> LockLevelsScreen(nav)
            Route.DialPad -> {
                val starter = rememberCallStarter(chat)
                DialPadScreen(chat, nav, onCall = { conv, line -> nav.openChat(conv); starter.start(conv, "audio", line) })
            }
            Route.Bridges -> BridgesScreen(chat.bridgeAccess, onBack = { nav.pop() }, store = chat.store, onOpenChat = { nav.openChat(it) })
        }
        }
        }
    }
}

/** Do not disturb: a call that would ring shows here instead, without sound, with Join (§6.12). */
@Composable
private fun QuietCallBanner(chat: Chat) {
    val call by chat.callManager.quietCall.collectAsState()
    val c = call ?: return
    val starter = rememberCallStarter(chat)
    val e = chat.store.entry(c.conv)
    val title = e?.let(chat.store::title) ?: "Someone"
    val text = if (e?.isGroup == true) "${if (c.video) "Video" else "Voice"} call in $title" else "$title is calling"
    val recorded = com.amolven.homewren.core.calls.Recordings.before(c, chat.store::isMe, chat.store::personName)
    QuietCallBannerLayout(text, c.video, onJoin = { starter.join(c) }, onDismiss = { chat.callManager.dismissQuiet() }, recorded = recorded)
}

/** The quiet call banner's look: the call, "Do not disturb · not ringing", Join and close (also rendered for review). */
@Composable
internal fun QuietCallBannerLayout(text: String, video: Boolean, onJoin: () -> Unit, onDismiss: () -> Unit, recorded: String? = null) {
    val c = Nilaya.colors
    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, top = 4.dp, bottom = 4.dp).clip(RoundedCornerShape(16.dp))
            .background(c.surface2).padding(start = 16.dp, end = 4.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        NIcon(if (video) NIcons.Video else NIcons.Phone, tint = c.fg, size = 22.dp)
        Column(modifier = Modifier.weight(1f)) {
            NText(text, style = Nilaya.type.bodyStrong, maxLines = 1)
            NText("Do not disturb · not ringing", style = Nilaya.type.meta, color = c.muted, maxLines = 1)
            recorded?.let { NText("● $it", style = Nilaya.type.meta, color = c.danger, maxLines = 1) }
        }
        NButton("Join", onClick = onJoin)
        com.amolven.nilaya.ui.NIconButton(NIcons.Close, "Dismiss", onClick = onDismiss, tint = c.muted)
    }
}

/** While in a call on another screen: who, how long, and a tap back to the call. */
@Composable
private fun CallBar(chat: Chat) {
    val s by chat.callManager.state.collectAsState()
    if (!s.active) return
    val context = LocalContext.current
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(s.phase) {
        while (true) {
            now = System.currentTimeMillis()
            delay(1_000)
        }
    }
    val title = chat.store.entry(s.conv)?.let(chat.store::title) ?: "Call"
    val status = when (s.phase) {
        CallManager.Phase.Connecting -> "Connecting…"
        CallManager.Phase.Outgoing -> s.call?.takeIf { it.bridged }?.let(com.amolven.homewren.core.api.Phone::remoteText) ?: "Ringing…"
        else -> Calls.clock(now - s.since)
    }
    val rv by chat.callManager.roomVersion.collectAsState()
    val micOn = remember(rv) { chat.callManager.micOn() }
    CallBarLayout(
        title, status, video = s.kind == "video", micOn = micOn,
        recording = s.recording?.let { "Recording, " + com.amolven.homewren.core.calls.Recordings.startedBy(it.by, chat.store::isMe, chat.store::personName) }, note = s.recordingNote,
        onMic = { chat.callManager.toggleMic() }, onEnd = { chat.callManager.hangUp() },
    ) { context.startActivity(CallActivity.intent(context)) }
}

/**
 * The mini call bar (§3, `ca-minibar`): under the app bar, a 56 dp pill in the accent container: "Call with Charlie ·
 * 0:42" over "Tap to return", mute, and end in red. The whole bar returns to the call (also rendered for review).
 */
@Composable
internal fun CallBarLayout(
    title: String,
    status: String,
    video: Boolean,
    micOn: Boolean = true,
    onMic: () -> Unit = {},
    onEnd: () -> Unit = {},
    recording: String? = null,
    note: String? = null,
    onClick: () -> Unit,
) {
    val c = Nilaya.colors
    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, bottom = 4.dp).height(56.dp).clip(RoundedCornerShape(28.dp))
            .background(c.accentSoft)
            .clickable(role = Role.Button, onClickLabel = "Back to the call with $title", onClick = onClick)
            .padding(start = 18.dp, end = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        NIcon(if (video) NIcons.Video else NIcons.Phone, tint = c.onAccentSoft, size = 20.dp)
        Column(modifier = Modifier.weight(1f)) {
            NText("Call with $title · $status", style = Nilaya.type.bodyStrong, color = c.onAccentSoft, maxLines = 1)
            // Being recorded matters more than how to go back (§6.9).
            if (recording != null) Row(
                modifier = Modifier.padding(top = 2.dp).clip(CircleShape).background(Color(0xFF450A0A)).padding(horizontal = 8.dp, vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Box(Modifier.size(8.dp).clip(CircleShape).background(Color(0xFFEF4444)))
                NText(recording, style = Nilaya.type.meta, color = Color.White, maxLines = 1)
            } else NText(note ?: "Tap to return", style = Nilaya.type.meta, color = c.onAccentSoft, maxLines = 1)
        }
        Box(
            modifier = Modifier.size(44.dp).clip(CircleShape).clickable(role = Role.Switch, onClickLabel = if (micOn) "Mute" else "Unmute", onClick = onMic),
            contentAlignment = Alignment.Center,
        ) { NIcon(if (micOn) NIcons.Mic else NIcons.MicOff, tint = c.onAccentSoft, size = 22.dp, description = if (micOn) "Mute" else "Unmute") }
        Box(
            modifier = Modifier.size(44.dp).clip(CircleShape).background(Color(0xFFC62828)).clickable(role = Role.Button, onClickLabel = "End call", onClick = onEnd),
            contentAlignment = Alignment.Center,
        ) { NIcon(NIcons.End, tint = Color.White, size = 22.dp, description = "End call") }
    }
}

/**
 * Android 14 shows incoming calls full screen only for apps allowed to (calling apps by default). After the first
 * call, offer the setting once; the account screen keeps a way there.
 */
@Composable
private fun FullScreenIntentPrompt(chat: Chat) {
    if (Build.VERSION.SDK_INT < 34) return
    val context = LocalContext.current
    val s by chat.callManager.state.collectAsState()
    var show by remember { mutableStateOf(false) }
    LaunchedEffect(s.phase) {
        show = s.phase == CallManager.Phase.Idle && chat.settings.fullScreenPromptDue && !chat.settings.askedFullScreenIntent &&
            !canUseFullScreenIntent(context)
    }
    if (!show) return
    fun done() {
        show = false
        chat.settings.askedFullScreenIntent = true
        chat.settings.fullScreenPromptDue = false
    }
    NDialog(onDismiss = ::done, title = "Show calls on the lock screen?") {
        NMeta("Android shows incoming calls full screen only for apps you allow. Without it, a call is a notification at the top of the screen.")
        NButtonRow(modifier = Modifier.padding(top = 12.dp)) {
            NButton("Not now", onClick = ::done, style = NButtonStyle.Secondary)
            NButton("Allow", onClick = {
                done()
                openFullScreenIntentSettings(context)
            })
        }
    }
}

/** Whether incoming calls can show full screen (always before Android 14). */
fun canUseFullScreenIntent(context: Context): Boolean =
    Build.VERSION.SDK_INT < 34 || context.getSystemService(NotificationManager::class.java).canUseFullScreenIntent()

@SuppressLint("InlinedApi")
fun openFullScreenIntentSettings(context: Context) {
    runCatching {
        context.startActivity(
            Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, Uri.parse("package:${context.packageName}")).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
        )
    }.onFailure {
        runCatching {
            context.startActivity(
                Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            )
        }
    }
}

/** Android 13+: asks once for the notification permission, the first time someone is signed in. */
@Composable
private fun AskForNotifications(chat: Chat) {
    if (Build.VERSION.SDK_INT < 33) return
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { }
    LaunchedEffect(Unit) {
        if (!chat.settings.askedNotifications) {
            chat.settings.askedNotifications = true
            launcher.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }
}
