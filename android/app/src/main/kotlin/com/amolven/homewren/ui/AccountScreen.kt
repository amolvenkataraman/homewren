package com.amolven.homewren.ui

import android.annotation.SuppressLint
import android.content.Intent
import android.net.Uri
import android.os.PowerManager
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.autofill.ContentType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.NIcon
import com.amolven.nilaya.ui.NChevron
import com.amolven.nilaya.ui.NBanner
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.draw.clip
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.clickable
import androidx.compose.foundation.border
import androidx.compose.foundation.background
import com.amolven.homewren.core.api.Device
import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.text.Times
import com.amolven.homewren.delivery.Delivery
import com.amolven.homewren.session.Chat
import com.amolven.nilaya.ui.NActionRow
import com.amolven.nilaya.ui.NAppBar
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonRow
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NCard
import com.amolven.nilaya.ui.NChoiceCell
import com.amolven.nilaya.ui.NDialog
import com.amolven.nilaya.ui.NFactRow
import com.amolven.nilaya.ui.NIconButton
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NListRow
import com.amolven.nilaya.ui.NMeta
import com.amolven.nilaya.ui.NSectionLabel
import com.amolven.nilaya.ui.NTag
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTextField
import com.amolven.nilaya.ui.Nilaya
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonPrimitive
import com.amolven.homewren.core.text.now
import com.amolven.homewren.core.state.Presence
import kotlinx.datetime.Instant
import kotlinx.datetime.TimeZone

/** The phone's part of Settings ([SettingsView]): background delivery, calls on the lock screen, the crash log. */
private class PhoneSettings(
    private val chat: Chat,
    private val context: android.content.Context,
    crashPicker: Boolean,
    private val searchPeople: (suspend (String) -> List<com.amolven.homewren.core.api.User>)?,
) : SettingsDevice {
    private var background by mutableStateOf(chat.settings.backgroundDelivery)
    private var discordLayout by mutableStateOf(chat.settings.discordLayout)
    private var crashLog by mutableStateOf(com.amolven.homewren.CrashLog.read(context))
    private var crashDialog by mutableStateOf(crashPicker)

    override val version: String = appVersion(context)
    override val pages: Map<String, String> = mapOf("appearance" to "Chat layout")
    override val notificationsMeta: String get() = if (background) "Stay connected" else "Only while the app is open"

    @Composable override fun Rows(open: (String) -> Unit) {
        NListRow(
            "Chat layout",
            meta = if (discordLayout) "Discord · left-aligned cozy rows" else "Bubbles · iMessage & Google Messages style",
            icon = NIcons.Chat,
            trailing = { NChevron() },
            onClick = { open("appearance") },
        )
    }

    @Composable override fun Page(id: String) {
        if (id == "appearance") {
            Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                NSectionLabel("Message style", Modifier.padding(top = 8.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                    NChoiceCell("Bubbles", selected = !discordLayout, modifier = Modifier.weight(1f)) {
                        discordLayout = false
                        chat.settings.discordLayout = false
                    }
                    NChoiceCell("Discord", selected = discordLayout, modifier = Modifier.weight(1f)) {
                        discordLayout = true
                        chat.settings.discordLayout = true
                    }
                }
                NMeta(
                    if (discordLayout) "All messages align on the left with avatars, bold names, and inline timestamps."
                    else "Your messages appear in blue bubbles on the right, and others on the left.",
                )
            }
            return
        }
        Column(modifier = Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            NSectionLabel("Messages with the app closed", Modifier.padding(top = 8.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                NChoiceCell("Stay connected", selected = background, modifier = Modifier.weight(1f)) {
                    background = true
                    chat.settings.backgroundDelivery = true
                    Delivery.update(context)
                }
                NChoiceCell("Only while open", selected = !background, modifier = Modifier.weight(1f)) {
                    background = false
                    chat.settings.backgroundDelivery = false
                    Delivery.update(context)
                }
            }
            NMeta(
                if (background) "The app keeps one connection to your server open, shown by a quiet \"Connected\" notification. Nothing goes through Google."
                else "New messages arrive only while the app is open. No notifications otherwise.",
            )
            if (background && !ignoringBatteryOptimizations(context)) {
                NActionRow(NIcons.Bell, "Let it run in the background", "Exempt the app from battery optimisation so the phone doesn't cut the connection") {
                    requestBatteryExemption(context)
                }
            }
            if (background) {
                NActionRow(NIcons.Bell, "Hide persistent notification", "Turn off the \"Background connection\" category while keeping message & call alerts") {
                    openChannelSettings(context, com.amolven.homewren.notify.Notifier.CONNECTION)
                }
            }
            NActionRow(NIcons.Bell, "Notification categories", "Configure message, call, and background notification channels") {
                openAppNotificationSettings(context)
            }
            if (!canUseFullScreenIntent(context)) {
                NActionRow(NIcons.Phone, "Show calls on the lock screen", "Allow full-screen notifications, so incoming calls fill the screen") {
                    chat.settings.askedFullScreenIntent = true
                    openFullScreenIntentSettings(context)
                }
            }
        }
    }

    @Composable override fun LastRows(act: (String?, suspend () -> Unit) -> Unit) {
        crashLog?.let { log ->
            val n = com.amolven.homewren.CrashLog.count(log)
            NListRow(
                "Send crash log to…", meta = "The app crashed ${if (n == 1) "once" else "$n times"} · stack traces only, no messages",
                icon = NIcons.Alert, trailing = { NChevron() }, onClick = { crashDialog = true },
            )
        }
        CrashDialog(act)
    }

    @Composable private fun CrashDialog(act: (String?, suspend () -> Unit) -> Unit) {
        val cs = chat.session
        val store = chat.store
        val log = crashLog
        if (crashDialog && log != null) {
            CrashLogDialog(
                crashes = com.amolven.homewren.CrashLog.count(log),
                me = store.me?.addr,
                search = searchPeople ?: { q -> cs?.api?.users(q).orEmpty() },
                onDismiss = { crashDialog = false },
                onDelete = {
                    crashDialog = false
                    com.amolven.homewren.CrashLog.clear(context)
                    crashLog = null
                    act("Crash log deleted.") {}
                },
                onSend = { person ->
                    crashDialog = false
                    val who = person.displayName.ifBlank { person.addr }
                    act("Crash log sent to $who.") {
                        val session = cs ?: error("Not signed in.")
                        val conv = session.createConversation("direct", listOf(person.addr)) ?: error("Couldn't open a chat with $who.")
                        val job = session.send(conv.id, com.amolven.homewren.CrashLog.message(context, log)) ?: error("Couldn't send the crash log.")
                        // On its way is enough: it's in the outbox and goes when the connection is back.
                        kotlinx.coroutines.withTimeoutOrNull(15_000) { job.join() }
                        val failed = store.entry(conv.id)?.pending?.firstOrNull { it.status == com.amolven.homewren.core.state.Pending.Status.Failed }
                        if (failed != null) error(failed.error ?: "Couldn't send the crash log.")
                        com.amolven.homewren.CrashLog.clear(context)
                        crashLog = null
                    }
                },
            )
        }
    }

    @Composable override fun picturePicker(onPicked: (com.amolven.homewren.core.api.Upload) -> Unit): () -> Unit {
        val launcher = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri -> uri?.let { onPicked(UriUpload(context, it)) } }
        return { launcher.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly)) }
    }
}

/**
 * Settings on the phone. [crashPicker] and [searchPeople] are for rendering on the computer: the crash log's picker
 * open, and people without a server.
 */
@Composable
fun AccountScreen(
    chat: Chat,
    nav: Nav,
    start: String = "main",
    crashPicker: Boolean = false,
    searchPeople: (suspend (String) -> List<com.amolven.homewren.core.api.User>)? = null,
) {
    val context = LocalContext.current
    val device = remember(chat, context) { PhoneSettings(chat, context, crashPicker, searchPeople) }
    SettingsView(chat, device, nav, start)
}

private fun ignoringBatteryOptimizations(context: android.content.Context): Boolean =
    context.getSystemService(PowerManager::class.java)?.isIgnoringBatteryOptimizations(context.packageName) == true

/** The system's own "allow background activity" prompt; on refusal, its settings list. */
@SuppressLint("BatteryLife") // a messaging app whose only delivery is its own connection: the documented use case
private fun requestBatteryExemption(context: android.content.Context) {
    val direct = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:${context.packageName}"))
    runCatching { context.startActivity(direct) }.onFailure {
        runCatching { context.startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)) }
    }
}

private fun openChannelSettings(context: android.content.Context, channelId: String) {
    val intent = Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS).apply {
        putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
        putExtra(Settings.EXTRA_CHANNEL_ID, channelId)
    }
    runCatching { context.startActivity(intent) }.onFailure { openAppNotificationSettings(context) }
}

private fun openAppNotificationSettings(context: android.content.Context) {
    val intent = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).apply {
        putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
    }
    runCatching { context.startActivity(intent) }
}

private fun appVersion(context: android.content.Context): String =
    runCatching { context.packageManager.getPackageInfo(context.packageName, 0).versionName }.getOrNull().orEmpty()
