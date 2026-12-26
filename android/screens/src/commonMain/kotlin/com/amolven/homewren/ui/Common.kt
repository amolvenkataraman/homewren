package com.amolven.homewren.ui

import com.amolven.homewren.core.api.userMessage
import com.amolven.homewren.core.thisDevice
import com.amolven.homewren.core.state.Presence
import com.amolven.homewren.core.state.PresenceState

import kotlinx.coroutines.delay
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.unit.sp
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.foundation.layout.offset
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import coil3.compose.LocalPlatformContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import coil3.compose.AsyncImage
import coil3.PlatformContext
import coil3.request.ImageRequest
import com.amolven.homewren.core.state.ConnState
import com.amolven.homewren.core.text.Texts
import com.amolven.nilaya.ui.NAvatar
import com.amolven.nilaya.ui.NAvatarColors
import com.amolven.nilaya.ui.NBadge
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NBanner
import com.amolven.nilaya.ui.NOverlay
import com.amolven.nilaya.ui.NSheetOverlay
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.NTone
import com.amolven.nilaya.ui.Nilaya

/**
 * An image from a signed URL (§6.6). Signed URLs change every time the server serves them, so the caches are keyed
 * by what the image is ([key]: the file id and variant), and a refreshed URL hits the same cache entry.
 */
fun imageRequest(context: PlatformContext, url: String, key: String): ImageRequest =
    ImageRequest.Builder(context).data(url).diskCacheKey(key).memoryCacheKey(key).build()

/**
 * A person's (or group's) picture (§2.3): their photo when they have one, cropped to the shape, else their initials on
 * their own colour ([key]: a stable id or address; the name by default). People are circles, [group]s rounded squares.
 */
@Composable
fun PersonAvatar(
    name: String,
    avatarUrl: String?,
    avatarId: String?,
    modifier: Modifier = Modifier,
    size: Dp = 40.dp,
    group: Boolean = false,
    key: String = name,
    network: String? = null,
    external: Int = 0,
    ring: androidx.compose.ui.graphics.Color = com.amolven.nilaya.ui.Nilaya.colors.bg,
    /** Presence (§6.12): null draws nothing (groups, bots, other servers, bridged people their bridge hasn't reported). */
    presence: PresenceState? = null,
) {
    val context = LocalPlatformContext.current
    Box(modifier = modifier.size(size)) {
        NAvatar(NAvatarColors.initials(name), description = Presence.describe(name, presence), size = size, color = NAvatarColors.of(key), group = group)
        if (avatarUrl != null) {
            val request = remember(avatarUrl, avatarId) { imageRequest(context, avatarUrl, "avatar:${avatarId ?: avatarUrl}") }
            AsyncImage(
                model = request, contentDescription = null, contentScale = ContentScale.Crop,
                modifier = Modifier.matchParentSize().clip(if (group) RoundedCornerShape(30) else CircleShape),
            )
        }
        // Chat marks: the network badge for a person on another network ([network]), or how many in a group ([external]).
        val icon = networkIcon(network)
        if (icon != null || external > 0) {
            val b = (size * 0.5f).coerceAtLeast(16.dp)
            com.amolven.nilaya.ui.NNetworkBadge(
                icon, count = if (group) external else 0, size = b, ring = ring,
                modifier = Modifier.align(Alignment.BottomEnd).offset(x = 3.dp, y = 3.dp),
                description = if (group) "$external on other networks" else "On ${com.amolven.homewren.core.api.Networks.label(network)}",
            )
        }
        // Presence: the bottom-end corner, or the top-end one when a network badge has that.
        if (presence != null && !group) {
            val busy = icon != null || external > 0
            val nudge = if (size >= 64.dp) 0.dp else 2.dp
            com.amolven.nilaya.ui.NPresenceDot(
                presence.toN(), size = com.amolven.nilaya.ui.presenceSizeFor(size), ring = ring,
                ringWidth = if (size >= 64.dp) 3.dp else 2.dp,
                modifier = Modifier.align(if (busy) Alignment.TopEnd else Alignment.BottomEnd).offset(x = nudge, y = if (busy) -nudge else nudge),
            )
        }
    }
}

/** The design system's shape for a presence state. */
fun PresenceState.toN(): com.amolven.nilaya.ui.NPresence = when (this) {
    PresenceState.Online -> com.amolven.nilaya.ui.NPresence.Online
    PresenceState.Mobile -> com.amolven.nilaya.ui.NPresence.Mobile
    PresenceState.Away -> com.amolven.nilaya.ui.NPresence.Away
    PresenceState.Dnd -> com.amolven.nilaya.ui.NPresence.Dnd
    PresenceState.Offline -> com.amolven.nilaya.ui.NPresence.Offline
}

/** A network's glyph for the chat marks: null for HFCP and local people. */
fun networkIcon(net: String?): com.amolven.nilaya.ui.NIcons? = when (net?.lowercase()) {
    null, "", "hfcp" -> null
    "xmpp" -> com.amolven.nilaya.ui.NIcons.NetXmpp
    "matrix" -> com.amolven.nilaya.ui.NIcons.NetMatrix
    com.amolven.homewren.core.api.Phone.TEL -> com.amolven.nilaya.ui.NIcons.Phone
    com.amolven.homewren.core.api.Networks.OTHER -> com.amolven.nilaya.ui.NIcons.NetOther
    else -> com.amolven.nilaya.ui.NIcons.NetBridge
}

/** The unread count on a conversation (§3 ChatRow badge). */
@Composable
fun UnreadBadge(count: Int, modifier: Modifier = Modifier) {
    if (count <= 0) return
    NBadge(count, modifier.semantics { contentDescription = "$count unread" })
}

/**
 * The banners every signed-in screen shows: the server is in test mode (§4: a persistent warning; not at a loopback
 * address, spec §5.4's test-mode display exception), and how the connection stands when it isn't live.
 */
@Composable
fun StatusBanners(chat: ChatHost) {
    val vpnBlocks by chat.vpnBlocks.collectAsState()
    val version by chat.store.version.collectAsState()
    val conn by chat.conn.collectAsState()
    val disc = remember(version) { chat.store.discovery }
    val m = Modifier.padding(start = 16.dp, end = 16.dp, bottom = 8.dp)
    // Spec §5.4's loopback test-mode exception: a test-mode server at localhost (adb reverse) shows no banner.
    val waived = remember(version) { chat.security()?.testModeWaived == true }
    if (disc?.insecure == true && !waived) {
        NBanner("This server is in test mode: nothing to or from it is encrypted. Don't use it for real conversations.", m, tone = NTone.Danger)
    }
    val error = chat.startError
    // A connection that comes up quickly (every launch, every return to the app) shows nothing: the banner appears
    // only once connecting has taken a couple of seconds.
    var slow by remember { mutableStateOf(false) }
    LaunchedEffect(conn) {
        slow = false
        if (conn == ConnState.Connecting || conn == ConnState.Offline) {
            delay(2_000)
            slow = true
        }
    }
    when {
        error != null && !chat.store.ready -> NBanner("$error Trying again…", m, icon = NIcons.CloudOff)
        !slow -> {}
        vpnBlocks && conn != ConnState.Live && chat.store.ready -> NBanner(VPN_BLOCKS, m, tone = NTone.Warning, icon = NIcons.CloudOff)
        conn == ConnState.Offline && chat.store.ready -> NBanner("Offline. Showing what's saved on this $thisDevice.", m, icon = NIcons.CloudOff)
        conn == ConnState.Connecting && chat.store.ready -> NBanner("Connecting…", m, icon = NIcons.Refresh)
        else -> {}
    }
}

/**
 * A panel at the bottom of the screen (message actions, attach, the lock's details), in its own window so it can be
 * opened from anywhere in a screen ([NSheetOverlay]: edge to edge, reaching the bottom of the screen under the
 * navigation bar); closed by a tap above it, by pulling its handle down, or back.
 */
@Composable
fun SheetOverlay(onDismiss: () -> Unit, content: @Composable ColumnScope.() -> Unit) = NSheetOverlay(onDismiss, content)

/**
 * A full-screen layer over everything (the photo viewer): its own black window, behind the status and navigation
 * bars too, with light bar icons. Content that must stay clear of the bars pads itself (safeDrawing).
 */
@Composable
fun FullScreen(onDismiss: () -> Unit, content: @Composable BoxScope.() -> Unit) {
    NOverlay(onDismiss, dim = 0f, darkStatus = true, darkNav = true) {
        Box(modifier = Modifier.fillMaxSize().background(androidx.compose.ui.graphics.Color.Black), content = content)
    }
}

/** Whether the phone is set to 24-hour time (Android: DateFormat.is24HourFormat). */
@Composable
expect fun use24Hour(): Boolean

/**
 * The mini call bar (§3) while a call is minimised, shown under the app bar of the chat list and of a chat. The app
 * provides it (the call itself lives in the app module); nothing by default.
 */
val LocalCallBar = androidx.compose.runtime.staticCompositionLocalOf<@Composable () -> Unit> { {} }

/**
 * Whether this is a computer with a pointer and a keyboard: messages can be selected with the mouse and show their
 * actions beside them, Enter sends, bubbles are wider. The desktop app provides true.
 */
val LocalDesktop = androidx.compose.runtime.staticCompositionLocalOf { false }

/** A section header in a full-width list (§3 SectionHeader): padding 20 top, 8 bottom, 16 at the sides. */
@Composable
fun SectionHeader(text: String) =
    com.amolven.nilaya.ui.NSectionLabel(text, Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp, bottom = 8.dp))

/**
 * An address as shown under a name: a bridged person's `matrix/bob:matrix.org` (the server's own domain dropped),
 * anyone else's without a network scheme (§3.2).
 */
fun shownAddr(addr: String, domain: String?): String =
    if (com.amolven.homewren.core.api.Bridges.isBridgedAddr(addr)) com.amolven.homewren.core.api.Bridges.stripDomain(addr, domain)
    else com.amolven.homewren.core.api.Reaching.displayAddr(addr)

/** The phone itself forbade the direct way to the server at home (spec §4.1). */
const val VPN_BLOCKS = "Your VPN keeps this app from reaching your server over the home Wi-Fi. While the internet at home is down, turn the VPN off."

/** Runs [block], showing a failure in [onError] in the person's words. */
internal suspend fun guarded(host: String, onError: (String?) -> Unit, block: suspend () -> Unit) {
    onError(null)
    try {
        block()
    } catch (e: kotlinx.coroutines.CancellationException) {
        throw e
    } catch (e: Exception) {
        onError(e.userMessage(host))
    }
}
