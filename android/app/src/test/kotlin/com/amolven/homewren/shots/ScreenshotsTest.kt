package com.amolven.homewren.shots

import org.robolectric.RuntimeEnvironment
import com.amolven.homewren.ui.showCall
import com.amolven.homewren.ui.showApp
import com.amolven.homewren.ui.HomewrenApp
import com.amolven.homewren.core.state.ConnState
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowCompat
import androidx.core.view.ViewCompat
import androidx.core.graphics.Insets
import androidx.compose.runtime.remember
import androidx.compose.runtime.mutableStateOf
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.WindowInsets
import android.os.Bundle
import android.content.Intent
import android.app.Application
import android.graphics.Bitmap
import android.graphics.Canvas
import android.os.Looper
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import com.amolven.homewren.calls.AudioRoute
import com.amolven.homewren.calls.AudioRoutes
import com.amolven.homewren.calls.CallEndedLayout
import com.amolven.homewren.calls.GroupCallLayout
import com.amolven.homewren.calls.OneToOneLayout
import com.amolven.homewren.calls.IncomingLayout
import com.amolven.homewren.calls.TileFrame
import com.amolven.homewren.core.api.Discovery
import com.amolven.homewren.core.api.Hfcp
import com.amolven.homewren.core.api.SyncSnapshot
import com.amolven.homewren.core.api.User
import com.amolven.homewren.core.net.ConvLevel
import com.amolven.homewren.core.net.LockState
import com.amolven.homewren.ui.ConvLockBadge
import com.amolven.homewren.ui.LockLevelsScreen
import com.amolven.homewren.ui.LockSheetFrame
import com.amolven.homewren.ui.ConvSecurityContent
import com.amolven.homewren.ui.InfoScreen
import com.amolven.homewren.ui.PeopleScreen
import com.amolven.homewren.ui.SignInScreen
import com.amolven.homewren.session.Chat
import com.amolven.homewren.session.SavedSession
import com.amolven.homewren.ui.CallBarLayout
import com.amolven.homewren.ui.ChatScreen
import com.amolven.homewren.ui.LockPill
import com.amolven.homewren.ui.ConversationsScreen
import com.amolven.homewren.ui.Nav
import com.amolven.homewren.ui.PersonAvatar
import com.amolven.homewren.ui.Route
import com.amolven.homewren.ui.SecurityContent
import com.amolven.homewren.ui.ThirdPartyWarningBody
import com.amolven.nilaya.ui.NCard
import com.amolven.nilaya.ui.NButton
import com.amolven.nilaya.ui.NButtonStyle
import com.amolven.nilaya.ui.NDialog
import com.amolven.homewren.ui.SheetOverlay
import com.amolven.homewren.ui.warningKey
import com.amolven.homewren.ui.MessageActionsSheet
import com.amolven.homewren.ui.DeleteDialog
import com.amolven.homewren.ui.EmojiDialog
import com.amolven.homewren.ui.ImageViewer
import com.amolven.homewren.ui.AccountScreen
import com.amolven.homewren.ui.SearchScreen
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import com.amolven.nilaya.ui.NIcons
import com.amolven.nilaya.ui.NSheet
import com.amolven.nilaya.ui.NText
import com.amolven.nilaya.ui.Nilaya
import java.io.File
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * The app's screens rendered on the computer (no emulator, no phone): Robolectric's native graphics draw the real
 * composables. Run with
 *
 *     HOMEWREN_SHOTS_DIR=/some/dir ./gradlew :app:testDebugUnitTest --tests '*ScreenshotsTest*'
 *
 * (without HOMEWREN_SHOTS_DIR the normal test run skips this class). Each render goes through the real entry path: the
 * manifest's window theme, [showApp] or [showCall] (edge to edge, the system bar icons), [HomewrenApp] where a whole
 * screen is shown, the bundled font, a phone's system bar insets, and the phone's font size. Sheets and dialogs are
 * the real windows the app opens (drawn over the activity with their own dim, as the window manager would), and the
 * system bars are drawn the way Android draws them for the window that controls them: the status bar icons, the
 * gesture handle or the three buttons, and the translucent scrim Android adds behind three buttons when a window asks
 * for "contrast enforcement" with a transparent bar. Live video can't render on the JVM, so video frames are
 * placeholders.
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w412dp-h915dp-port-night-420dpi", application = Application::class)
class ScreenshotsTest {
    private val dir = File(System.getProperty("homewren.shots.dir") ?: "build/shots").apply { mkdirs() }

    /** An activity with the window theme the manifest gives MainActivity (or CallActivity), set before it starts. */
    class ShotActivity : ComponentActivity() {
        override fun onCreate(savedInstanceState: Bundle?) {
            setTheme(intent.getIntExtra("theme", com.amolven.nilaya.ui.R.style.Theme_Nilaya))
            super.onCreate(savedInstanceState)
        }
    }

    /**
     * A phone: its size in dp, its density, its status bar, and its navigation (a gesture handle, or three buttons in
     * a 48 dp bar).
     */
    data class Device(val width: Int, val height: Int, val dpi: Int, val status: Int, val nav: Int, val buttons: Boolean)

    /** A Pixel 7: gesture navigation, a tall status bar around the camera. */
    private val pixel7 = Device(412, 915, 420, 40, 24, buttons = false)

    /**
     * A Galaxy S22-class phone at its default resolution and display size (1080 px wide at 450 dpi), with Samsung's
     * default three-button navigation.
     */
    private val s22 = Device(384, 832, 450, 28, 48, buttons = true)

    private fun idle(times: Int) = repeat(times) { shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(200)) }

    /**
     * Renders [content] in a window set up as the app sets up its own: [light] for a phone in light mode, on [device]
     * ([width] in dp overrides its width, keeping its shape), at the phone's [fontScale], [call] for the call window,
     * and [keyboard] (dp) for an open keyboard.
     */
    private fun shot(
        name: String,
        light: Boolean = false,
        width: Int? = null,
        device: Device = pixel7,
        fontScale: Float = 1f,
        call: Boolean = false,
        keyboard: Int = 0,
        waitMs: Long = 0,
        content: @Composable () -> Unit,
    ) {
        val w = width ?: device.width
        val h = w * device.height / device.width
        RuntimeEnvironment.setQualifiers("w${w}dp-h${h}dp-port-${if (light) "notnight" else "night"}-${device.dpi}dpi")
        RuntimeEnvironment.setFontScale(fontScale)
        try {
            render(name, device, call, keyboard, waitMs, content)
        } finally {
            RuntimeEnvironment.setFontScale(1f)
        }
    }

    private fun render(name: String, device: Device, call: Boolean, keyboard: Int, waitMs: Long, content: @Composable () -> Unit) {
        val theme = if (call) com.amolven.homewren.R.style.Theme_Homewren_Call else com.amolven.nilaya.ui.R.style.Theme_Nilaya
        val intent = Intent(RuntimeEnvironment.getApplication(), ShotActivity::class.java).putExtra("theme", theme)
        val controller = Robolectric.buildActivity(ShotActivity::class.java, intent).setup()
        val activity = controller.get()
        if (call) activity.showCall(content) else activity.showApp(content)
        idle(2)

        val density = activity.resources.displayMetrics.density
        val status = (device.status * density).toInt()
        val nav = (device.nav * density).toInt()
        val ime = (keyboard * density).toInt()
        val insets = WindowInsetsCompat.Builder()
            .setInsets(WindowInsetsCompat.Type.statusBars(), Insets.of(0, status, 0, 0))
            .setInsets(WindowInsetsCompat.Type.navigationBars(), Insets.of(0, 0, 0, nav))
            .apply { if (ime > 0) setInsets(WindowInsetsCompat.Type.ime(), Insets.of(0, 0, 0, ime)) }
            .setVisible(WindowInsetsCompat.Type.ime(), ime > 0)
            .build()
        val decor = activity.window.decorView
        ViewCompat.dispatchApplyWindowInsets(decor, insets)
        idle(4)
        // Dialogs and sheets are windows of their own; they get the insets of the part of the screen they cover.
        windows().drop(1).forEach { (root, params) -> ViewCompat.dispatchApplyWindowInsets(root, insetsFor(params, status, nav, ime)) }
        idle(15)
        // Delays in effects (the connection banner's) run on the real clock, not the looper's.
        if (waitMs > 0) {
            Thread.sleep(waitMs)
            idle(5)
        }
        windows().drop(1).forEach { (root, params) -> ViewCompat.dispatchApplyWindowInsets(root, insetsFor(params, status, nav, ime)) }
        idle(5)

        val bitmap = Bitmap.createBitmap(decor.width, decor.height, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(bitmap)
        decor.draw(canvas)
        // The windows above the activity, bottom to top, each over the dim it asks for. The bars are controlled by
        // the topmost window that fills the screen (a floating dialog doesn't take them over).
        var barsWindow: android.view.Window = activity.window
        for ((root, params) in windows().drop(1)) {
            if (params.flags and android.view.WindowManager.LayoutParams.FLAG_DIM_BEHIND != 0) {
                canvas.drawColor(android.graphics.Color.argb((params.dimAmount * 255).toInt(), 0, 0, 0))
            }
            val full = params.width == android.view.ViewGroup.LayoutParams.MATCH_PARENT && params.height == android.view.ViewGroup.LayoutParams.MATCH_PARENT
            // The window manager gives a window that "fits" the system bars (a dialog's default) only the screen
            // between them; one that doesn't (edge to edge) gets the whole screen. Robolectric doesn't, so lay the
            // window out in its frame here, and place it at its gravity.
            val (fitTop, fitBottom) = fits(params, status, nav)
            val frameH = canvas.height - fitTop - fitBottom
            val wSpec = if (params.width == android.view.ViewGroup.LayoutParams.MATCH_PARENT) exactly(canvas.width) else atMost(canvas.width)
            val hSpec = if (params.height == android.view.ViewGroup.LayoutParams.MATCH_PARENT) exactly(frameH) else atMost(frameH)
            root.measure(wSpec, hSpec)
            root.layout(0, 0, root.measuredWidth, root.measuredHeight)
            val left = (canvas.width - root.width) / 2f
            val top = when {
                params.gravity and android.view.Gravity.VERTICAL_GRAVITY_MASK == android.view.Gravity.BOTTOM -> (canvas.height - fitBottom - root.height).toFloat()
                else -> fitTop + (frameH - root.height) / 2f
            }
            canvas.save()
            canvas.translate(left, top)
            root.draw(canvas)
            canvas.restore()
            if (full) windowOf(root)?.let { barsWindow = it }
        }
        if (ime > 0) drawKeyboard(canvas, density, ime, nav, dark = !WindowCompat.getInsetsController(barsWindow, barsWindow.decorView).isAppearanceLightNavigationBars)
        drawSystemBars(canvas, density, status, nav, device.buttons, barsWindow)
        File(dir, "$name.png").outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
        controller.pause().stop().destroy()
        idle(2)
    }

    private fun exactly(px: Int) = android.view.View.MeasureSpec.makeMeasureSpec(px, android.view.View.MeasureSpec.EXACTLY)
    private fun atMost(px: Int) = android.view.View.MeasureSpec.makeMeasureSpec(px, android.view.View.MeasureSpec.AT_MOST)

    /** How much of the top and bottom a window's frame leaves to the system bars (its fitInsetsTypes). */
    private fun fits(params: android.view.WindowManager.LayoutParams, status: Int, nav: Int): Pair<Int, Int> {
        val types = params.fitInsetsTypes
        val top = if (types and android.view.WindowInsets.Type.statusBars() != 0) status else 0
        val bottom = if (types and android.view.WindowInsets.Type.navigationBars() != 0) nav else 0
        return top to bottom
    }

    /** The insets a window sees: the bars it overlaps (none, for one that fits them), and the keyboard. */
    private fun insetsFor(params: android.view.WindowManager.LayoutParams, status: Int, nav: Int, ime: Int): WindowInsetsCompat {
        val (fitTop, fitBottom) = fits(params, status, nav)
        return WindowInsetsCompat.Builder()
            .setInsets(WindowInsetsCompat.Type.statusBars(), Insets.of(0, status - fitTop, 0, 0))
            .setInsets(WindowInsetsCompat.Type.navigationBars(), Insets.of(0, 0, 0, nav - fitBottom))
            .apply { if (ime > 0) setInsets(WindowInsetsCompat.Type.ime(), Insets.of(0, 0, 0, maxOf(0, ime - fitBottom))) }
            .setVisible(WindowInsetsCompat.Type.ime(), ime > 0)
            .build()
    }

    /** Every window on screen, bottom to top (the activity first), with its layout parameters. */
    @Suppress("UNCHECKED_CAST")
    private fun windows(): List<Pair<android.view.View, android.view.WindowManager.LayoutParams>> {
        val global = Class.forName("android.view.WindowManagerGlobal")
        val wm = global.getMethod("getInstance").invoke(null)
        fun <T> field(name: String) = global.getDeclaredField(name).apply { isAccessible = true }.get(wm) as List<T>
        val views = field<android.view.View>("mViews")
        val params = field<android.view.WindowManager.LayoutParams>("mParams")
        return views.zip(params).filter { it.first.isAttachedToWindow && it.first.visibility == android.view.View.VISIBLE }
    }

    /** The Window a root view belongs to (a DecorView knows its PhoneWindow). */
    private fun windowOf(root: android.view.View): android.view.Window? =
        runCatching { root.javaClass.getDeclaredField("mWindow").apply { isAccessible = true }.get(root) as android.view.Window }.getOrNull()

    /**
     * The system bars over everything, as Android draws them for [window]: its status bar colour and icons, and its
     * navigation bar: a gesture handle, or three buttons over the bar's colour. With three buttons and a transparent
     * bar, Android adds its own scrim when the window enforces contrast (AOSP DecorView.calculateBarColor: 90% white
     * behind dark buttons, 40% black behind light ones); gesture navigation never gets one.
     */
    private fun drawSystemBars(canvas: Canvas, density: Float, status: Int, nav: Int, buttons: Boolean, window: android.view.Window) {
        val bars = WindowCompat.getInsetsController(window, window.decorView)
        val darkIcons = bars.isAppearanceLightStatusBars
        val darkNav = bars.isAppearanceLightNavigationBars
        val w = canvas.width.toFloat()
        val h = canvas.height.toFloat()
        @Suppress("DEPRECATION")
        val statusColor = window.statusBarColor
        if (android.graphics.Color.alpha(statusColor) != 0) canvas.drawRect(0f, 0f, w, status.toFloat(), android.graphics.Paint().apply { color = statusColor })
        val ink = android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply {
            color = if (darkIcons) 0xFF1F1F1F.toInt() else 0xFFFFFFFF.toInt()
            textSize = 14 * density
            typeface = android.graphics.Typeface.DEFAULT_BOLD
        }
        val mid = status / 2f
        canvas.drawText("9:41", 24 * density, mid + 5 * density, ink)
        // Battery, Wi-Fi and signal, simplified.
        val right = w - 24 * density
        canvas.drawRoundRect(right - 22 * density, mid - 6 * density, right, mid + 6 * density, 3 * density, 3 * density, ink)
        canvas.drawCircle(right - 36 * density, mid, 6 * density, ink)
        val tri = android.graphics.Path().apply {
            moveTo(right - 48 * density, mid + 6 * density); lineTo(right - 62 * density, mid + 6 * density); lineTo(right - 48 * density, mid - 7 * density); close()
        }
        canvas.drawPath(tri, ink)
        // The camera cutout.
        canvas.drawCircle(w / 2, mid, minOf(8 * density, status / 3f), android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply { color = 0xFF000000.toInt() })
        val navInk = android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply {
            color = if (darkNav) 0xCC1F1F1F.toInt() else 0xCCFFFFFF.toInt()
        }
        if (!buttons) {
            val hw = 54 * density
            val hy = h - nav / 2f
            canvas.drawRoundRect(w / 2 - hw, hy - 2 * density, w / 2 + hw, hy + 2 * density, 2 * density, 2 * density, navInk)
            return
        }
        @Suppress("DEPRECATION")
        var navColor = window.navigationBarColor
        if (android.graphics.Color.alpha(navColor) == 0 && window.isNavigationBarContrastEnforced) navColor = if (darkNav) 0xE6FFFFFF.toInt() else 0x66000000
        if (android.graphics.Color.alpha(navColor) != 0) canvas.drawRect(0f, h - nav, w, h, android.graphics.Paint().apply { color = navColor })
        // Recents, home, back (Samsung's order; AOSP puts back on the left).
        val cy = h - nav / 2f
        val r = 8 * density
        val stroke = android.graphics.Paint(navInk).apply { style = android.graphics.Paint.Style.STROKE; strokeWidth = 2 * density }
        canvas.drawRoundRect(w * 0.2f - r * 0.8f, cy - r * 0.8f, w * 0.2f + r * 0.8f, cy + r * 0.8f, 2 * density, 2 * density, stroke)
        canvas.drawRoundRect(w / 2 - r, cy - r, w / 2 + r, cy + r, 4 * density, 4 * density, stroke)
        val back = android.graphics.Path().apply { moveTo(w * 0.8f + r * 0.5f, cy - r); lineTo(w * 0.8f - r * 0.5f, cy); lineTo(w * 0.8f + r * 0.5f, cy + r) }
        canvas.drawPath(back, stroke)
    }

    /** An open keyboard: [ime] px from the bottom of the screen (its height plus the navigation bar under it). */
    private fun drawKeyboard(canvas: Canvas, density: Float, ime: Int, nav: Int, dark: Boolean) {
        val w = canvas.width.toFloat()
        val h = canvas.height.toFloat()
        canvas.drawRect(0f, h - ime, w, h, android.graphics.Paint().apply { color = if (dark) 0xFF1B1B1F.toInt() else 0xFFE8EAED.toInt() })
        val key = android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply { color = if (dark) 0xFF3A3A40.toInt() else 0xFFFFFFFF.toInt() }
        val rows = listOf(10, 9, 9, 5)
        val top = h - ime + 48 * density
        val rowH = (ime - nav - 56 * density) / rows.size
        rows.forEachIndexed { i, n ->
            val kw = (w - 8 * density) / 10
            val start = (w - kw * n) / 2
            for (k in 0 until n) {
                val l = start + k * kw + 3 * density
                val t = top + i * rowH + 4 * density
                val wide = if (i == 3 && k == 2) kw * 3 else kw
                if (i == 3 && k > 2) continue
                canvas.drawRoundRect(l, t, l + wide - 6 * density, t + rowH - 8 * density, 6 * density, 6 * density, key)
            }
        }
    }

    // ------------------------------------------------------------------ demo household

    private val me = User(id = "u_alice", addr = "alice", displayName = "Alice")

    private fun discovery(api: String, media: String, insecure: Boolean = false) = Hfcp.json.decodeFromString(
        Discovery.serializer(),
        """{"hfcp":"0.1","api":"$api","insecure":$insecure,"profiles":["core","media","search","calls"],"calls":{"v":2,"udp":7882,"tcp":7881},
           "third_party":{"refused":true,"list_version":"2026-12-14.2","hosts":256,"warnings":[]}}""",
    )

    private fun session(origin: String, media: String) = SavedSession(
        origin = origin, api = "$origin/v1", token = "t", deviceId = "d_phone", username = "alice", user = me,
        discovery = discovery("$origin/v1", media, insecure = origin.startsWith("http://")),
    )

    private fun member(addr: String, name: String, readN: Int, owner: Boolean = false) =
        """{"addr":"$addr","display_name":"$name","role":"${if (owner) "owner" else "member"}","read_n":$readN,"avatar":null}"""

    private fun msg(conv: String, n: Int, from: String, at: String, text: String) =
        """{"id":"m_${conv}_$n","conv":"$conv","n":$n,"from":{"addr":"$from","device":"d_$from"},"ts":{"recv":"2026-12-14T$at:00Z"},
           "type":"msg.text","body":{"text":"$text"},"reply_to":null,"persist":true,"origin":null,"edited":false,"deleted":false,"reactions":{}}"""

    private val snapshot: SyncSnapshot by lazy {
        val family = listOf(
            msg("c_family", 1, "charlie", "16:02", "Dinner at ours on Sunday?"),
            msg("c_family", 2, "bob", "16:05", "Yes! I'll bring dessert"),
            msg("c_family", 3, "alice", "16:07", "Count us in. Dave wants to bake bread"),
            msg("c_family", 4, "dave", "16:20", "Sourdough is on. Need a bigger oven though"),
            msg("c_family", 5, "charlie", "17:41", "Lovely. Come at 6"),
        )
        val bob = listOf(msg("c_bob", 1, "bob", "18:10", "Can you pick up the kids at 5?"), msg("c_bob", 2, "alice", "18:12", "Sure, see you at 7"))
        val charlie = listOf(msg("c_charlie", 1, "charlie", "18:55", "Call me when you're free"))
        val frank = listOf(
            msg("c_frank", 1, "frank@jabber.org", "17:52", "Are you around this weekend? Thinking of a hike"),
            msg("c_frank", 2, "alice", "17:55", "Saturday works. Ridge trail?"),
            msg("c_frank", 3, "frank@jabber.org", "17:58", "Perfect, I'll bring the maps").replace("\"reactions\":{}", "\"reactions\":{\"👍\":[\"alice\"]}"),
        )
        Hfcp.json.decodeFromString(
            SyncSnapshot.serializer(),
            """{"seq":40,"conversations":[
                 {"id":"c_family","type":"group","title":"Family","host":null,"federation":"off","history":"joined",
                  "members":[${member("alice", "Alice", 5, true)},${member("bob", "Bob", 5)},${member("charlie", "Charlie", 5)},${member("dave", "Dave", 4)}],
                  "last_n":5,"created_at":"2026-12-01T10:00:00Z"},
                 {"id":"c_bob","type":"direct","title":null,"host":null,"federation":"off","history":"joined",
                  "members":[${member("alice", "Alice", 2, true)},${member("bob", "Bob", 2, true)}],"last_n":2,"created_at":"2026-12-01T10:00:00Z"},
                 {"id":"c_charlie","type":"direct","title":null,"host":null,"federation":"off","history":"joined",
                  "members":[${member("alice", "Alice", 0, true)},${member("charlie", "Charlie", 1, true)}],"last_n":1,"created_at":"2026-12-01T10:00:00Z"},
                 $frankConv],
               "messages":{"c_family":[${family.joinToString(",")}],"c_bob":[${bob.joinToString(",")}],"c_charlie":[${charlie.joinToString(",")}],
                 "c_frank":[${frank.joinToString(",")}]}}""",
        )
    }

    /**
     * An external chat (`tier: external`): Frank is on XMPP at jabber.org, reached through the server's XMPP gateway.
     * Features as the server maps XMPP (store.networkFeatures): no guaranteed delete, disappearing messages, shared history, calls or bots.
     */
    private val frankConv =
        """{"id":"c_frank","type":"direct","title":null,"host":null,"federation":"on","history":"joined","tier":"external",
            "features":["edit","reactions","replies","read","files"],
            "members":[${member("alice", "Alice", 3, true)},
              {"addr":"frank@jabber.org","display_name":"Frank","role":"owner","read_n":3,"avatar":null,"kind":"person","network":"xmpp"}],
            "security":{"level":"platform","parties":[
              {"kind":"network","name":"jabber.org","host":"jabber.org","level":"platform","why":"Frank's XMPP server. It sees these messages."}]},
            "last_n":3,"created_at":"2026-12-10T10:00:00Z"}"""

    /**
     * Chat marks (SPEC "Chat marks"): Frank on XMPP (yellow), a group with Frank on XMPP and Dave bridged from Discord,
     * Grace bridged from WhatsApp through a bridge on a cloud host that decrypts (red), Erin's paired server reached
     * through Tailscale (amber, an HFCP chat: no badge), and Bob at home (green).
     */
    private val marks: SyncSnapshot by lazy {
        val bridged = { addr: String, name: String, net: String, remote: String, readN: Int ->
            """{"addr":"$addr","display_name":"$name","role":"member","read_n":$readN,"avatar":null,"kind":"bridged",
                "bridged":{"net":"$net","remote":"$remote"}}"""
        }
        val hike = listOf(
            msg("c_hike", 1, "frank@jabber.org", "16:31", "Ridge trail at 8?"),
            msg("c_hike", 2, "discord/80351110224678912", "16:40", "Count me in for Saturday"),
            msg("c_hike", 3, "alice", "16:44", "Great, I'll book the cabin"),
            msg("c_hike", 4, "frank@jabber.org", "16:50", "I'll bring the board games"),
        )
        val grace = listOf(
            msg("c_grace", 1, "whatsapp/+447700900123", "15:02", "Are you coming to the market tomorrow?"),
            msg("c_grace", 2, "alice", "15:10", "Yes, around ten"),
        )
        val erin = listOf(
            msg("c_erin", 1, "erin@chat.erin.example", "14:20", "The new oven works!"),
            msg("c_erin", 2, "alice", "14:22", "Send a photo of the first loaf"),
        )
        val bob = listOf(msg("c_bob", 1, "bob", "18:10", "Can you pick up the kids at 5?"), msg("c_bob", 2, "alice", "18:12", "Sure, see you at 7"))
        val frank = listOf(
            msg("c_frank", 1, "frank@jabber.org", "17:52", "Are you around this weekend? Thinking of a hike"),
            msg("c_frank", 2, "alice", "17:55", "Saturday works. Ridge trail?"),
            msg("c_frank", 3, "frank@jabber.org", "17:58", "Perfect, I'll bring the maps"),
        )
        Hfcp.json.decodeFromString(
            SyncSnapshot.serializer(),
            """{"seq":40,"conversations":[
                 {"id":"c_bob","type":"direct","title":null,"host":null,"federation":"off","history":"joined",
                  "members":[${member("alice", "Alice", 2, true)},${member("bob", "Bob", 2, true)}],"last_n":2,"created_at":"2026-12-01T10:00:00Z"},
                 $frankConv,
                 {"id":"c_hike","type":"group","title":"Weekend hike","host":null,"federation":"on","history":"joined","tier":"external",
                  "features":["edit","reactions","replies","read","files"],
                  "bridges":[{"net":"discord","name":"Discord"}],
                  "members":[${member("alice", "Alice", 4, true)},${member("bob", "Bob", 4)},
                    {"addr":"frank@jabber.org","display_name":"Frank","role":"member","read_n":4,"avatar":null,"kind":"person","network":"xmpp"},
                    ${bridged("discord/80351110224678912", "Dave", "discord", "dave_bakes", 3)}],
                  "security":{"level":"platform","parties":[
                    {"kind":"network","name":"jabber.org","host":"jabber.org","level":"platform","why":"Frank's XMPP server. It sees these messages."},
                    {"kind":"bridge","name":"Discord","host":"discord.com","level":"platform","why":"Dave is on Discord, through your server's bridge. Discord sees these messages."}]},
                  "last_n":4,"created_at":"2026-12-10T10:00:00Z"},
                 {"id":"c_grace","type":"direct","title":null,"host":null,"federation":"on","history":"joined","tier":"external",
                  "features":["reactions","replies","read","files"],
                  "bridges":[{"net":"whatsapp","name":"WhatsApp"}],
                  "members":[${member("alice", "Alice", 2, true)},${bridged("whatsapp/+447700900123", "Grace", "whatsapp", "+44 7700 900123", 1)}],
                  "security":{"level":"compromised","parties":[
                    {"kind":"bridge","name":"WhatsApp bridge","host":"wa-bridge.cloudhost.example","level":"compromised","why":"The bridge runs on a cloud host that can read these messages."}]},
                  "last_n":2,"created_at":"2026-12-10T10:00:00Z"},
                 {"id":"c_erin","type":"direct","title":null,"host":null,"federation":"on","history":"joined",
                  "members":[${member("alice", "Alice", 2, true)},${member("erin@chat.erin.example", "Erin", 2)}],
                  "security":{"level":"middleman","parties":[
                    {"kind":"hfcp","name":"Erin's house","host":"chat.erin.example","level":"secure","why":"Paired and verified on 3 December."},
                    {"kind":"tunnel","name":"Tailscale","host":"erin.tail51f2.ts.net","level":"middleman","why":"Erin's server is reached through Tailscale."}]},
                  "last_n":2,"created_at":"2026-12-10T10:00:00Z"}],
               "messages":{"c_bob":[${bob.joinToString(",")}],"c_frank":[${frank.joinToString(",")}],"c_hike":[${hike.joinToString(",")}],
                 "c_grace":[${grace.joinToString(",")}],"c_erin":[${erin.joinToString(",")}]}}""",
        )
    }

    /** One chat per lock level (spec §5.4, five levels), and an older paired HFCP server with fewer features. */
    private val levels: SyncSnapshot by lazy {
        fun conv(id: String, title: String, federation: String, security: String?, extra: String = "") =
            """{"id":"$id","type":"group","title":"$title","host":null,"federation":"$federation","history":"joined",
                "members":[${member("alice", "Alice", 1, true)},${member("bob", "Bob", 1)}],$extra
                ${security?.let { "\"security\":$it," } ?: ""}"last_n":1,"created_at":"2026-12-01T10:00:00Z"}"""
        val convs = listOf(
            conv("c_local", "Family", "off", null),
            conv(
                "c_paired", "Grace's house", "on",
                """{"level":"secure","parties":[{"kind":"hfcp","name":"Grace's house","host":"chat.grace.home","level":"secure","why":"Paired and verified on 2 December."}]}""",
                """"features":["reactions","replies","edit","delete","read","files","shared_history","calls"],""",
            ),
            frankConv,
            conv(
                "c_cousins", "Cousins", "on",
                """{"level":"middleman","parties":[
                    {"kind":"hfcp","name":"Erin's house","host":"chat.erin.example","level":"secure","why":"Paired and verified on 3 December."},
                    {"kind":"tunnel","name":"Tailscale","host":"erin.tail51f2.ts.net","level":"middleman","why":"Erin's server is reached through Tailscale."}]}""",
            ),
            conv(
                "c_old", "Old friends", "on",
                """{"level":"compromised","parties":[{"kind":"hfcp","name":"chat.oldfriends.example","host":"chat.oldfriends.example","level":"compromised","why":"Its certificate no longer matches the one you paired with."}]}""",
            ),
        )
        val msgs = listOf("c_local", "c_paired", "c_cousins", "c_old").joinToString(",") { id ->
            // Alice writes in the older paired server's chat, so her slightly discoloured bubbles show (three tones).
            val from = if (id == "c_paired") "alice" else "bob"
            "\"$id\":[${msg(id, 1, from, "18:02", "See you on Sunday")}]"
        }
        snapshotOf("""{"seq":9,"conversations":[${convs.joinToString(",")}],"messages":{$msgs,"c_frank":[${msg("c_frank", 1, "frank@jabber.org", "17:58", "Perfect, I'll bring the maps")}]}}""")
    }

    private fun chat(
        origin: String,
        media: String,
        refusal: String? = null,
        data: SyncSnapshot? = snapshot,
        conn: ConnState = ConnState.Live,
    ): Chat {
        val chat = Chat.get(RuntimeEnvironment.getApplication())
        chat.store.reset()
        chat.showForReview(session(origin, media), refusal, conn = conn)
        data?.let(chat.store::bootstrap)
        return chat
    }

    /** No one signed in: the sign-in screen. */
    private fun signedOut(): Chat {
        val chat = Chat.get(RuntimeEnvironment.getApplication())
        chat.store.reset()
        chat.showForReview(null)
        return chat
    }

    /** As if the person had already read the third-party explanation for this server (it shows once). */
    private fun acknowledge(chat: Chat) = chat.acknowledgeWarnings(warningKey(chat.saved!!.origin, chat.thirdPartyWarnings))

    private fun snapshotOf(json: String) = Hfcp.json.decodeFromString(SyncSnapshot.serializer(), json)

    /** The whole app, as MainActivity shows it, opened at [conv] (or the chat list). */
    @Composable
    private fun App(chat: Chat, conv: String? = null) {
        HomewrenApp(chat, remember { mutableStateOf(conv) })
    }

    /**
     * A still frame of a pulsing skeleton, as with the phone's "Remove animations": Robolectric's looper can't idle
     * past an endless animation.
     */
    @Composable
    private fun Still(content: @Composable () -> Unit) =
        androidx.compose.runtime.CompositionLocalProvider(com.amolven.nilaya.ui.LocalReduceMotion provides true, content = content)

    /** Inside the system bars, as [HomewrenApp] puts every screen. */
    @Composable
    private fun Insets(content: @Composable () -> Unit) {
        Box(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing)) { content() }
    }

    private val home = "https://chat.alice.home"
    private val homeMedia = "wss://media.alice.home"
    private val tailnet = "https://house.tail0c3a.ts.net:8443"

    private fun nav() = Nav(mutableStateListOf(Route.Conversations.encode()))

    // ------------------------------------------------------------------ the screens

    /**
     * Every render, in one test: Compose's main dispatcher is made once per JVM, on the first test's main looper, so
     * in a second Robolectric test of the same run effects (LaunchedEffect: opening a conversation) never run.
     */
    @Test
    fun renders() {
        // HOMEWREN_SHOTS_ONLY=presence: just the presence renders (android-*.png).
        if (System.getenv("HOMEWREN_SHOTS_ONLY") == "presence") {
            presence()
            return
        }
        // HOMEWREN_SHOTS_ONLY=local: just the local access renders (local-*.png).
        if (System.getenv("HOMEWREN_SHOTS_ONLY") == "local") {
            localAccess()
            return
        }
        // HOMEWREN_SHOTS_ONLY=builtin: just the built-in bridge renders (android-*.png).
        if (System.getenv("HOMEWREN_SHOTS_ONLY") == "builtin") {
            builtinBridges()
            return
        }
        // HOMEWREN_SHOTS_ONLY=prodfix: just the production-readiness renders (android-*.png).
        if (System.getenv("HOMEWREN_SHOTS_ONLY") == "prodfix") {
            prodfix()
            return
        }
        // HOMEWREN_SHOTS_ONLY=phone: just calls and texts through a phone bridge (android-phone-*.png).
        if (System.getenv("HOMEWREN_SHOTS_ONLY") == "phone") {
            phoneLines()
            return
        }
        // HOMEWREN_SHOTS_ONLY=records: leaving a voicemail, and call recording (records-*.png).
        if (System.getenv("HOMEWREN_SHOTS_ONLY") == "records") {
            callRecords()
            return
        }
        // HOMEWREN_SHOTS_ONLY=cards: polls, lists, pins, send later, children's accounts and account limits (cards-*.png).
        if (System.getenv("HOMEWREN_SHOTS_ONLY") == "cards") {
            cards()
            return
        }
        cards()
        chats()
        external()
        // The lock's sheets before the levels: the third-party explanation shows only until it has been read.
        lockSheets()
        lockLevels()
        bridges()
        states()
        refusal()
        calls()
        minimisedCall()
        phones()
        presence()
        builtinBridges()
        localAccess()
        phoneLines()
        callRecords()
    }

    /** Leaving a message after an unanswered call (§6.9), and calls being recorded. */
    private fun callRecords() {
        val lock: @Composable () -> Unit = { LockPill(LockState.Secure) }
        val avatar: @Composable () -> Unit = { PersonAvatar("Bob", null, null, size = 128.dp) }
        val call = com.amolven.homewren.core.api.Call("k_1", "c_vm", by = "alice", state = "ended", endReason = "missed", takesVoicemail = true)
        fun row(n: Int, from: String, at: String, type: String, rest: String) =
            """{"id":"m_v$n","conv":"c_vm","n":$n,"from":{"addr":"$from","device":"d_x"},"ts":{"recv":"2026-12-14T$at:00Z"},"type":"$type",$rest,
                "reply_to":null,"persist":true,"origin":null,"edited":false,"deleted":false,"reactions":{}}"""
        fun missed(id: String, by: String, at: String) = """"call":{"id":"$id","conv":"c_vm","kind":"audio","by":"$by","state":"ended","started_at":"2026-12-14T$at:00Z",
            "ended_at":"2026-12-14T$at:45Z","end_reason":"missed","takes_voicemail":true}"""
        val rows = listOf(
            row(1, "alice", "17:02", "msg.text", """"body":{"text":"Are you home for dinner?"}"""),
            row(2, "bob", "17:20", "hfcp.call", missed("k_0", "bob", "17:20")),
            row(3, "bob", "17:21", "msg.file", """"voicemail":{"call":"k_0","seconds":14},"files":[{"id":"f_1","name":"Voicemail.wav","size":448044,"mime":"audio/wav","url":"https://chat.alice.home/v1/media/f_1"}]"""),
            row(4, "alice", "17:40", "hfcp.call", missed("k_1", "alice", "17:40")),
        )
        val chat = chat(home, homeMedia, data = snapshotOf(
            """{"seq":40,"conversations":[{"id":"c_vm","type":"direct","title":null,"host":null,"federation":"off","history":"joined","features":["files","calls","reactions","replies"],
                "members":[${member("alice", "Alice", 4, true)},${member("bob", "Bob", 4)}],"last_n":4,"created_at":"2026-12-01T10:00:00Z"}],"messages":{"c_vm":[${rows.joinToString(",")}]}}""",
        ))
        val levels = List(24) { 0.15f + 0.7f * kotlin.math.abs(kotlin.math.sin(it * 0.9f)) }
        val rec = com.amolven.homewren.calls.VoicemailRecorder.Phase.Recording
        val review = com.amolven.homewren.calls.VoicemailRecorder.Phase.Review
        fun vm(phase: com.amolven.homewren.calls.VoicemailRecorder.Phase, note: String? = null) =
            com.amolven.homewren.calls.VoicemailRecorder.State(phase, call, 14.2f, levels, note)
        @Composable fun Dialog(s: com.amolven.homewren.calls.VoicemailRecorder.State) {
            App(chat, "c_vm")
            com.amolven.homewren.ui.VoicemailLayout(s, "Bob", player = {
                com.amolven.homewren.ui.VoiceMessageRow(com.amolven.homewren.core.api.FileRef(id = "x", name = "Voicemail", durationMs = 14_200), 14, true, Nilaya.colors.fg, false)
            })
        }
        for ((suffix, light) in listOf("light" to true, "dark" to false)) {
            shot("records-vm-chat-$suffix", light = light) { App(chat, "c_vm") }
            shot("records-vm-recording-$suffix", light = light) { Dialog(vm(rec)) }
            shot("records-vm-review-$suffix", light = light) { Dialog(vm(review)) }
        }
        shot("records-vm-chat-font130-360dp", width = 360, fontScale = 1.3f) { App(chat, "c_vm") }
        shot("records-vm-review-font130-360dp", width = 360, fontScale = 1.3f) { Dialog(vm(review)) }
        shot("records-vm-offer", light = true) { Dialog(vm(com.amolven.homewren.calls.VoicemailRecorder.Phase.Offer)) }
        shot("records-vm-ringing", call = true) {
            OneToOneLayout("Bob", "Ringing…", null, lock, avatar, null, null, true, {}, true, false, AudioRoute(NIcons.Phone, "Phone", ""), {}, {}, {}, {}, {}, {}, onLeaveMessage = {})
        }
        shot("records-vm-ended", call = true) { CallEndedLayout("Bob", "No answer", avatar = avatar, onCallAgain = {}, onMessage = {}, onClose = {}, onLeaveMessage = {}) }
        shot("records-vm-settings", light = true) {
            chat.store.updateMe(chat.store.me!!.copy(voicemail = true))
            Insets { AccountScreen(chat, nav()) }
        }
        val on = com.amolven.homewren.calls.RecordingControls(by = "started by Alice", onToggle = {})
        val off = com.amolven.homewren.calls.RecordingControls(note = "Bob stopped the recording", onToggle = {})
        for ((name, r) in listOf("on" to on, "off" to off)) {
            shot("records-call-voice-$name", call = true) { OneToOne(video = false, controls = true, lock = lock, recording = r) }
            shot("records-call-group-$name", call = true) { Group(lock, r) }
        }
        shot("records-call-voice-font130-360dp", width = 360, fontScale = 1.3f, call = true) { OneToOne(video = false, controls = true, lock = lock, recording = on) }
        shot("records-call-video", call = true) { OneToOne(video = true, controls = true, lock = lock, recording = on) }
        shot("records-call-video-hidden", call = true) { OneToOne(video = true, controls = false, lock = lock, recording = on) }
        shot("records-call-pip", call = true) { com.amolven.homewren.calls.PipLayout(true) { Camera("Bob", Color(0xFF4A5D73), Color(0xFF1F2733)) } }
        shot("records-call-incoming", call = true) {
            IncomingLayout("Alice", "Voice call · Family", video = false, avatar = { PersonAvatar("Alice", null, null, size = 120.dp) }, lock = lock, onDecline = {}, onAnswer = {}, onReply = {}, recorded = "Being recorded by Alice")
        }
        val recRows = listOf(
            row(1, "alice", "18:00", "hfcp.call", """"call":{"id":"k_2","conv":"c_vm","kind":"audio","by":"alice","state":"ended","started_at":"2026-12-14T18:00:00Z","answered_at":"2026-12-14T18:00:05Z","ended_at":"2026-12-14T18:12:00Z","end_reason":"hangup","recorded":true}"""),
            row(2, "alice", "18:12", "hfcp.recording", """"fallback":"Call recording · 11 min","recording":{"call":"k_2","seconds":684},"files":[{"id":"f_2","name":"Call recording.ogg","size":2700000,"mime":"audio/ogg","duration_ms":684000,"url":"https://chat.alice.home/v1/media/f_2"}]"""),
            row(3, "bob", "18:40", "hfcp.recording", """"fallback":"Call recording · 2 min","recording":{"call":"k_3","seconds":120}"""),
        )
        val chat2 = chat(home, homeMedia, data = snapshotOf(
            """{"seq":40,"conversations":[{"id":"c_vm","type":"direct","title":null,"host":null,"federation":"off","history":"joined","features":["files","calls","reactions","replies"],
                "members":[${member("alice", "Alice", 3, true)},${member("bob", "Bob", 3)}],"last_n":3,"created_at":"2026-12-01T10:00:00Z"}],"messages":{"c_vm":[${recRows.joinToString(",")}]}}""",
        ))
        val bar: @Composable () -> Unit = { CallBarLayout("Charlie", "0:42", video = false, recording = "Recording, started by Alice", onClick = {}) }
        for ((suffix, light) in listOf("light" to true, "dark" to false)) shot("records-call-chat-$suffix", light = light) {
            androidx.compose.runtime.CompositionLocalProvider(com.amolven.homewren.ui.LocalCallBar provides bar) { Insets { ChatScreen(chat2, nav(), "c_vm", null) } }
        }
    }

    /**
     * Works without internet (spec §4.1): the settings page (at home, away, the VPN in the way, a server without it),
     * the lock's sheet at home, signing in at an address with its own certificate, and comparing the code.
     */
    private fun localAccess() {
        val chat = chat(home, homeMedia)
        // A made-up key: 32 bytes of the letter B.
        val pin = com.amolven.homewren.core.net.TlsPin("ed25519:QkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkI")
        val lan = com.amolven.homewren.core.net.LocalRoute("pinned", "https://192.168.1.10:8443", spki = listOf("sha256/x"))
        val vpn = com.amolven.homewren.core.net.LocalRoute("public_cert", home, connect = "10.8.0.1:443")
        val saved = session(home, homeMedia).copy(tlsPin = pin, routes = listOf(lan, vpn))
        val atHome = com.amolven.homewren.core.net.ReachState(true, "192.168.1.10:8443")
        val code = com.amolven.homewren.session.Ed25519.fingerprint(pin.key)!!
        for ((suffix, light) in listOf("dark" to false, "light" to true)) {
            chat.showForReview(saved, reach = atHome)
            shot("local-settings-$suffix", light = light) { Insets { AccountScreen(chat, nav()) } }
            shot("local-page-home-$suffix", light = light) { Insets { AccountScreen(chat, nav(), start = "local") } }
            shot("local-lock-$suffix", light = light) { Sheet({ App(chat) }) { SecurityContent(chat.security()!!, localAt = atHome.at) } }
            shot("local-signin-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg).padding(16.dp)) {
                        com.amolven.homewren.ui.OwnCertificateCard("192.168.1.10:8443", busy = false, onCheck = {})
                    }
                }
                com.amolven.homewren.ui.CompareCodeDialog("192.168.1.10:8443", code, {}, {}, {})
            }
        }
        chat.showForReview(saved)
        shot("local-page-away-font130-360dp", width = 360, fontScale = 1.3f) { Insets { AccountScreen(chat, nav(), start = "local") } }
        chat.showForReview(session(home, homeMedia).copy(tlsPin = pin))
        shot("local-page-none", light = true) { Insets { AccountScreen(chat, nav(), start = "local") } }
        val far = com.amolven.homewren.core.net.ReachState(true, "100.110.0.9:8443", viaUnknown = true)
        chat.showForReview(saved, reach = far)
        shot("local-lock-unknown-vpn", light = true) { Sheet({ App(chat) }) { SecurityContent(chat.security()!!, localAt = far.at) } }
        chat.showForReview(null)
        chat.offerPairing(com.amolven.homewren.core.net.PairingCode("https://192.168.1.10:8443", pin.key).encode())
        shot("local-link-offered", waitMs = 1200) { com.amolven.homewren.ui.SignInScreen(chat) }
        chat.showForReview(saved, conn = ConnState.Offline, vpnBlocks = true)
        shot("local-vpn-blocks", waitMs = 2600) { App(chat) }
        shot("local-page-vpn-blocks", light = true) { Insets { AccountScreen(chat, nav(), start = "local") } }
        chat.showForReview(session(home, homeMedia))
    }

    /**
     * Phone numbers through a bridge (§10.11): the dial pad, a chat with voicemail, a text that failed and a call log,
     * a calls-only chat, calls in progress with keypad and transfer, a call passed on, and who may use a line.
     */
    private fun phoneLines() {
        val tel = """"tier":"external","features":["files","calls"],"bridges":[{"id":"b_tel","net":"tel","name":"Phone"}],
            "security":{"level":"compromised","parties":[{"kind":"bridge","name":"Phone company","host":"sip.example.com","level":"compromised","why":"The phone company can hear calls and read texts."}]},"""
        fun out(n: String, read: Int) =
            """{"addr":"tel/$n","display_name":"${com.amolven.homewren.core.api.Phone.pretty(n)}","role":"member","read_n":$read,"avatar":null,"kind":"bridged","bridged":{"net":"tel","remote":"$n"}}"""
        fun conv(id: String, n: String, last: Int, extra: String = "") =
            """{"id":"$id","type":"direct","title":null,"host":null,"federation":"off","history":"joined",$tel$extra
                "members":[${member("alice", "Alice", last, true)},${out(n, last)}],"last_n":$last,"created_at":"2026-12-01T10:00:00Z"}"""
        fun row(n: Int, from: String, at: String, type: String, rest: String) =
            """{"id":"m_t$n","conv":"c_tel","n":$n,"from":{"addr":"$from","device":"d_x"},"ts":{"recv":"2026-12-14T$at:00Z"},"type":"$type",$rest,
                "reply_to":null,"persist":true,"origin":null,"edited":false,"deleted":false,"reactions":{}}"""
        val num = "+14155550123"
        val line = """"line":{"id":"b_tel/us","label":"+1 415 555 0100"}"""
        val rows = listOf(
            row(1, "tel/$num", "17:02", "msg.text", """"body":{"text":"Are you still coming on Friday?"}"""),
            row(2, "alice", "17:05", "msg.text", """"body":{"text":"Yes, around six"},"undelivered":"It’s a landline: it can’t get texts."""" + ""),
            row(3, "tel/$num", "17:20", "hfcp.call", """"call":{"id":"k_1","conv":"c_tel","kind":"audio","by":"tel/$num","state":"ended","started_at":"2026-12-14T17:20:00Z",
                "ended_at":"2026-12-14T17:20:50Z","end_reason":"missed",$line,"remote":{"addr":"tel/$num","state":"voicemail"}}"""),
            row(4, "tel/$num", "17:21", "msg.file", """"voicemail":{"call":"k_1","seconds":14},"files":[{"id":"f_1","name":"voicemail.wav","size":224044,"mime":"audio/wav","url":"https://chat.alice.home/v1/media/f_1"}]"""),
            row(5, "alice", "17:30", "hfcp.call", """"call":{"id":"k_2","conv":"c_tel","kind":"audio","by":"alice","state":"ended","started_at":"2026-12-14T17:30:00Z","answered_at":"2026-12-14T17:30:09Z",
                "ended_at":"2026-12-14T17:34:21Z",$line,"remote":{"addr":"tel/$num","state":"answered"},"transfer":{"to":"bob","call":"k_3","mode":"ask","state":"done"}}"""),
        )
        val chat = chat(home, homeMedia, data = snapshotOf(
            """{"seq":40,"conversations":[${conv("c_tel", num, 5)},${conv("c_only", "+16045550142", 0, "\"calls_only\":true,")}],"messages":{"c_tel":[${rows.joinToString(",")}],"c_only":[]}}""",
        ))
        val bob = com.amolven.homewren.core.api.LinePerson("bob", 60)
        val own = com.amolven.homewren.core.api.Line("b_tel/us", "tel", "+1 415 555 0100", "alice", own = true, available = true, people = listOf(bob))
        val shared = com.amolven.homewren.core.api.Line("b_bob/ca", "tel", "Home", "bob", own = false, available = true, minutesPerDay = 60, minutesLeft = 12)
        chat.store.learnNames(listOf(User(addr = "bob", displayName = "Bob")))
        chat.store.setLines(listOf(own, shared))
        val name = chat.store::personName
        val usage = listOf(
            com.amolven.homewren.core.api.LineUse("2026-12-13", "us", "bob", 4, 1510, 0.13, "USD"),
            com.amolven.homewren.core.api.LineUse("2026-12-14", "us", "alice", 9, 5400, 0.45, "USD"),
        )
        val bridge = com.amolven.homewren.core.api.Bridge(
            "b_tel", "tel", "Phone", owner = "alice", user = "*tel/alice", allowCalls = true,
            lines = listOf(com.amolven.homewren.core.api.BridgeLine("us", "+1 415 555 0100", listOf(bob))),
        )
        val users = listOf(
            com.amolven.homewren.core.api.AdminUser(addr = "alice", displayName = "Alice", admin = true),
            com.amolven.homewren.core.api.AdminUser(addr = "bob", displayName = "Bob"),
            com.amolven.homewren.core.api.AdminUser(addr = "charlie", displayName = "Charlie"),
        )
        val actions = com.amolven.homewren.ui.LineActions(remove = { _, _ -> }, usage = { usage }, add = { _, _, _ -> }, people = { users })

        @Composable
        fun InCall(status: String, note: String? = null, talking: Boolean = false, moving: Boolean = false, keypad: Boolean = false, live: Boolean = true) = OneToOneLayout(
            name = "+1 415 555 0123", status = status, warning = null, lock = { LockPill(LockState.NotSecure) },
            avatar = { PersonAvatar("+1 415 555 0123", null, null, size = 128.dp, key = "tel/$num") },
            remoteVideo = null, selfVideo = null, controlsVisible = true, onTap = {}, micOn = true, camOn = false,
            audio = AudioRoute(NIcons.Phone, "Phone", ""), onMinimize = {}, onMic = {}, onCamera = {}, onFlip = {}, onAudio = {}, onHangUp = {},
            phone = com.amolven.homewren.calls.PhoneControls(
                "+1 415 555 0100", note, if (talking) ({}) else null, if (moving) ({}) else null, if (live && !moving) ({}) else null, keypad, if (keypad) "12#" else "",
            ),
        )
        for ((suffix, light) in listOf("dark" to false, "light" to true)) {
            shot("android-phone-list-$suffix", light = light) { App(chat) }
            shot("android-phone-chat-$suffix", light = light) { App(chat, "c_tel") }
            shot("android-phone-calls-only-$suffix", light = light) { App(chat, "c_only") }
            shot("android-phone-dialpad-$suffix", light = light) { Insets { com.amolven.homewren.ui.DialPadScreen(chat, nav(), onCall = { _, _ -> }, initial = "4155550123") } }
            shot("android-phone-911-$suffix", light = light) { Insets { com.amolven.homewren.ui.DialPadScreen(chat, nav(), onCall = { _, _ -> }, initial = "911") } }
            shot("android-phone-line-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg).padding(16.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(16.dp)) {
                        com.amolven.homewren.ui.LinePeople(bridge, name, actions) {}
                        com.amolven.homewren.ui.LineUsage(bridge.lines, name, { usage }, initiallyOpen = true)
                        com.amolven.homewren.ui.SharedLines(listOf(shared), name) { usage }
                    }
                }
            }
            shot("android-phone-admin-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg).verticalScroll(rememberScrollState())) {
                        com.amolven.nilaya.ui.NAppBar("Bridges on this server", onBack = {})
                        com.amolven.homewren.ui.AdminBridgesList(listOf(bridge), users = users, lineActions = { actions }, name = name)
                    }
                }
            }
        }
        shot("android-phone-dialpad-small", device = s22, width = 320) { Insets { com.amolven.homewren.ui.DialPadScreen(chat, nav(), onCall = { _, _ -> }, initial = "4155550123") } }
        shot("android-phone-newchat", waitMs = 700) { Insets { PeopleScreen(chat, nav(), null, bridges = com.amolven.homewren.ui.PreviewBridges(listOf(bridge)), initialQuery = "415 555 0123") } }
        shot("android-phone-newchat-911", waitMs = 700) { Insets { PeopleScreen(chat, nav(), null, bridges = com.amolven.homewren.ui.PreviewBridges(listOf(bridge)), initialQuery = "911") } }
        shot("android-phone-add-bridge") { Insets { com.amolven.homewren.ui.BridgesScreen(com.amolven.homewren.ui.PreviewBridges(emptyList()), onBack = {}, initialAdd = "tel") } }
        shot("android-phone-call-ringing", call = true) { InCall("Ringing…", live = false) }
        shot("android-phone-call", call = true) { InCall("4:12") }
        shot("android-phone-call-keypad", call = true) { InCall("4:12", keypad = true) }
        shot("android-phone-call-keypad-small", device = s22, call = true, width = 320) { InCall("4:12", keypad = true) }
        shot("android-phone-call-keypad-asking", call = true, width = 360) { InCall("4:12", "You’re talking to Bob. The caller is on hold.", talking = true, moving = true, keypad = true) }
        shot("android-phone-call-asking", call = true) { InCall("4:12", "You’re talking to Bob. The caller is on hold.", talking = true, moving = true) }
        shot("android-phone-call-transfer", call = true) {
            InCall("4:12")
            SheetOverlay(onDismiss = {}) { com.amolven.homewren.calls.TransferChoices(listOf("bob"), name) { _, _ -> } }
        }
        shot("android-phone-incoming", call = true) {
            IncomingLayout(
                name = "+1 415 555 0123", subtitle = "Phone call · Transferred by Bob",
                avatar = { PersonAvatar("+1 415 555 0123", null, null, size = 128.dp, key = "tel/$num") }, video = false,
                lock = { LockPill(LockState.NotSecure) }, onAnswer = {}, onDecline = {},
            )
        }
    }

    /**
     * Built-in bridges (§10.10): Settings › Bridges' Matrix card (the form, running, logged out with the login form,
     * paused by the server, not turned on), Admin › Bridges' built-in section, and bridged Matrix people's presence:
     * Charlie (matrix/charlie:example.org) online in green in the chat list and a portal's members; Dave on Matrix
     * reported nothing, so he shows nothing.
     */
    private fun builtinBridges() {
        val mx = { addr: String, name: String, remote: String ->
            """{"addr":"$addr","display_name":"$name","role":"member","read_n":1,"avatar":null,"kind":"bridged","bridged":{"net":"matrix","remote":"$remote"}}"""
        }
        val portal = """"tier":"external","features":["edit","delete","reactions","replies","read","files"],"bridges":[{"id":"b_mx","net":"matrix","name":"Matrix"}],"""
        fun direct(id: String, addr: String, at: String, text: String, other: String, extra: String = "") =
            """{"id":"$id","type":"direct","title":null,"host":null,"federation":"off","history":"joined",$extra
                "members":[${member("alice", "Alice", 1, true)},$other],"last_n":1,"created_at":"2026-12-01T10:00:00Z"}""" to "\"$id\":[${msg(id, 1, addr, at, text)}]"
        val convs = listOf(
            direct("c_bob", "bob", "18:40", "Can you pick up the kids at 5?", member("bob", "Bob", 1)),
            direct("c_mx_charlie", "matrix/charlie:example.org", "18:12", "The slides are up, have a look", mx("matrix/charlie:example.org", "Charlie", "@charlie:example.org"), portal),
            direct("c_mx_dave", "matrix/dave:example.org", "16:05", "Back on Monday", mx("matrix/dave:example.org", "Dave", "@dave:example.org"), portal),
            direct(
                "c_mxbridge", "*matrix/alice", "09:12", "Matrix is connected as @alice:alice.home.",
                """{"addr":"*matrix/alice","display_name":"Matrix","role":"member","read_n":1,"avatar":null,"kind":"bot"}""", portal,
            ),
        )
        val club = """{"id":"c_club","type":"group","title":"Book club","host":null,"federation":"off","history":"joined",$portal
            "members":[${member("alice", "Alice", 2, true)},${mx("matrix/charlie:example.org", "Charlie", "@charlie:example.org")},${mx("matrix/dave:example.org", "Dave", "@dave:example.org")}],
            "last_n":2,"created_at":"2026-12-01T10:00:00Z"}"""
        val clubMsgs = listOf(msg("c_club", 1, "matrix/dave:example.org", "17:30", "Chapter 4 by Thursday?"), msg("c_club", 2, "matrix/charlie:example.org", "17:41", "Works for me"))
        val data = snapshotOf(
            """{"seq":40,"conversations":[${(convs.map { it.first } + club).joinToString(",")}],
               "messages":{${convs.joinToString(",") { it.second }},"c_club":[${clubMsgs.joinToString(",")}]}}""",
        )
        val chat = chat(home, homeMedia, data = data)
        chat.store.applyPresenceSnapshot(
            com.amolven.homewren.core.state.PresenceSnapshot(
                people = listOf(
                    com.amolven.homewren.core.state.PresenceInfo("bob", "online"),
                    com.amolven.homewren.core.state.PresenceInfo("matrix/charlie:example.org", "online"),
                    com.amolven.homewren.core.state.PresenceInfo("*matrix/alice", "online"),
                    com.amolven.homewren.core.state.PresenceInfo("*discord/alice", "online"),
                ),
                me = com.amolven.homewren.core.state.PresenceInfo("alice", "online", status = "auto"),
            ),
        )
        val P = com.amolven.homewren.ui.PreviewBridges.Companion
        val discord = P.PREVIEW_MINE.filter { it.net == "discord" }.map { it.copy(connected = true) }
        fun access(b: com.amolven.homewren.core.api.Bridge?, available: Boolean = true, why: String? = null) =
            com.amolven.homewren.ui.PreviewBridges(listOfNotNull(b) + discord, listOf(P.builtinOffer(b, available, why)))
        val running = P.builtinBridge("running")
        val loggedOut = P.builtinBridge("logged_out", device = null)
        val paused = P.builtinBridge("paused", note = "The Matrix worker stopped after crashing 5 times in 10 minutes. An admin can restart it.")
        val unverified = P.builtinBridge("running", verified = false)

        val users = listOf(
            com.amolven.homewren.core.api.AdminUser(addr = "alice", displayName = "Alice", admin = true, reach = "anyone"),
            com.amolven.homewren.core.api.AdminUser(addr = "bob", displayName = "Bob", reach = "anyone"),
            com.amolven.homewren.core.api.AdminUser(addr = "charlie", displayName = "Charlie", reach = "anyone"),
            com.amolven.homewren.core.api.AdminUser(addr = "dave", displayName = "Dave", reach = "household"),
        )
        val chosen = com.amolven.homewren.core.api.BuiltinAdmin(
            net = "matrix", name = "Matrix", federated = true, about = P.MATRIX_ABOUT, mode = "chosen",
            people = listOf(com.amolven.homewren.core.api.BuiltinPerson("alice", "Alice"), com.amolven.homewren.core.api.BuiltinPerson("bob", "Bob")),
            catchupMaxAge = 259_200, catchupMaxEvents = 1000,
            worker = com.amolven.homewren.core.api.BuiltinWorker("paused", restarts = 5, note = "Crashed 5 times in 10 minutes", since = "2026-12-15T09:12:00Z"),
            bridges = 2,
        )
        val everyone = chosen.copy(mode = "everyone", people = emptyList(), worker = com.amolven.homewren.core.api.BuiltinWorker("running", since = "2026-12-15T08:00:00Z", crypto = "goolm"), catchupMaxAge = 0)
        val allBridges = listOf(running) + discord + com.amolven.homewren.core.api.Bridge(
            "b_bob_mx", "matrix", "Matrix", owner = "bob", user = "*matrix/bob", federated = true,
            builtin = com.amolven.homewren.core.api.BuiltinInfo("matrix", "@bob:example.org", state = "logged_out"),
        )

        for ((suffix, light) in listOf("dark" to false, "light" to true)) {
            shot("android-bridges-builtin-empty-$suffix", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access(null), onBack = {}) } }
            shot("android-bridges-builtin-running-$suffix", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access(running), onBack = {}, store = chat.store) } }
            shot("android-bridges-builtin-loggedout-$suffix", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access(loggedOut), onBack = {}) } }
            shot("android-bridges-builtin-relogin-$suffix", light = light) {
                Insets { com.amolven.homewren.ui.BridgesScreen(access(loggedOut), onBack = {}, initialBuiltinForm = "matrix") }
            }
            shot("android-bridges-builtin-paused-$suffix", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access(paused), onBack = {}) } }
            shot("android-admin-builtin-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg).verticalScroll(rememberScrollState())) {
                        com.amolven.nilaya.ui.NAppBar("Bridges on this server", onBack = {})
                        com.amolven.homewren.ui.AdminBridgesList(allBridges, builtin = listOf(chosen), users = users)
                    }
                }
            }
            // The same, scrolled to the end: the worker and catching up.
            shot("android-admin-builtin-catchup-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg)) {
                        com.amolven.nilaya.ui.NAppBar("Bridges on this server", onBack = {})
                        Column(Modifier.weight(1f).verticalScroll(androidx.compose.foundation.ScrollState(1500))) {
                            com.amolven.homewren.ui.AdminBridgesList(allBridges, builtin = listOf(chosen), users = users)
                        }
                    }
                }
            }
            shot("android-chat-list-bridged-$suffix", light = light) { App(chat) }
            shot("android-members-bridged-$suffix", light = light) { Insets { InfoScreen(chat, nav(), "c_club") } }
        }
        // Once each: not turned on for Alice, an unverified device, and the admin's "everyone" with catching up off.
        shot("android-bridges-builtin-unavailable-dark") {
            Insets { com.amolven.homewren.ui.BridgesScreen(access(null, available = false, why = "An admin hasn't turned on the built-in Matrix bridge for you."), onBack = {}) }
        }
        shot("android-bridges-builtin-unverified-light", light = true) { Insets { com.amolven.homewren.ui.BridgesScreen(access(unverified), onBack = {}) } }
        shot("android-admin-builtin-everyone-dark") {
            Insets {
                Column(Modifier.fillMaxSize().background(Nilaya.colors.bg).verticalScroll(rememberScrollState())) {
                    com.amolven.nilaya.ui.NAppBar("Bridges on this server", onBack = {})
                    com.amolven.homewren.ui.AdminBridgesList(allBridges, builtin = listOf(everyone), users = users)
                }
            }
        }
    }

    /**
     * Production fixes: Account's "Send crash log to…" (the row and its picker), a notification reply that didn't go
     * ("Not sent: tap to retry"), and the lock when the phone's TLS check was blocked (amber, not green).
     */
    private fun prodfix() {
        val app = RuntimeEnvironment.getApplication()
        val alice = chat(home, homeMedia)
        // A crash log as the handler writes it (traces only).
        com.amolven.homewren.CrashLog.file(app).writeText(
            "time 2026-12-15T09:12:44Z · app 0.1.0 (14) · Android 35 · thread main\njava.lang.IllegalStateException\n\tat com.amolven.homewren.a.b(SourceFile:12)\n" +
                "\n----\n" +
                "time 2026-12-15T10:02:03Z · app 0.1.0 (14) · Android 35 · thread DefaultDispatcher-worker-2\njava.lang.NullPointerException\n\tat com.amolven.homewren.c.d(SourceFile:40)\n",
        )
        val people = listOf(User(addr = "bob", displayName = "Bob"), User(addr = "charlie", displayName = "Charlie"), User(addr = "dave", displayName = "Dave"))
        for ((suffix, light) in listOf("dark" to false, "light" to true)) {
            shot("android-account-crashlog-$suffix", light = light) { Insets { AccountScreen(alice, nav()) } }
            shot("android-crashlog-picker-$suffix", light = light, waitMs = 600) { Insets { AccountScreen(alice, nav(), crashPicker = true, searchPeople = { people }) } }
            val tls = com.amolven.homewren.core.net.TlsResult(com.amolven.homewren.core.net.TlsCheck.Unchecked, com.amolven.homewren.core.net.TlsPin("ed25519:K", "9141:6864"), "9141:6864", blocked = true)
            alice.showForReview(alice.saved, tls = tls)
            val blocked = alice.security()!!
            check(blocked.state == LockState.ThirdParty) { "a blocked TLS check is amber" }
            shot("android-lock-tls-blocked-$suffix", light = light) { Sheet({ App(alice) }) { SecurityContent(blocked) } }
            shot("android-account-tls-blocked-$suffix", light = light) { Insets { AccountScreen(alice, nav()) } }
            alice.showForReview(alice.saved)
        }
        com.amolven.homewren.CrashLog.clear(app)
        notSentShot(app, "android-notification-not-sent")
    }

    /**
     * The "Not sent: tap to retry" notification as Android lays it out: the platform's own expanded template, built
     * from the real Notification (the shade itself is the system's and can't render here), on a shade-like backdrop.
     */
    private fun notSentShot(app: Application, name: String) {
        RuntimeEnvironment.setQualifiers("w412dp-h915dp-port-notnight-420dpi")
        val n = com.amolven.homewren.notify.Notifier(app).notSentNotification("c_bob", "Bob", "On my way, 10 minutes", "t-1")
        // Robolectric's clock starts in 1970, so the header's time would read "in 57y": leave it out of the picture.
        n.extras.putBoolean(android.app.Notification.EXTRA_SHOW_WHEN, false)
        val views = android.app.Notification.Builder.recoverBuilder(app, n).createBigContentView()
            ?: android.app.Notification.Builder.recoverBuilder(app, n).createContentView()
        val density = app.resources.displayMetrics.density
        val w = (412 * density).toInt()
        val frame = android.widget.FrameLayout(app)
        val card = views.apply(app, frame)
        card.setBackgroundColor(android.graphics.Color.WHITE)
        frame.addView(card)
        frame.measure(exactly(w - (24 * density).toInt()), atMost((600 * density).toInt()))
        frame.layout(0, 0, frame.measuredWidth, frame.measuredHeight)
        val pad = (12 * density).toInt()
        val bitmap = Bitmap.createBitmap(w, frame.measuredHeight + 2 * pad, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(bitmap)
        canvas.drawColor(android.graphics.Color.rgb(0xDD, 0xE3, 0xEA))
        canvas.save()
        canvas.translate(pad.toFloat(), pad.toFloat())
        frame.draw(canvas)
        canvas.restore()
        File(dir, "$name.png").outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
        check(n.extras.getCharSequence(android.app.Notification.EXTRA_TEXT).toString() == com.amolven.homewren.notify.Notifier.NOT_SENT)
        check(n.actions.map { it.title.toString() } == listOf("Retry", "Open chat"))
    }

    /**
     * Presence (§6.12): Bob online, Charlie online on his phone, Dave away, Erin in do not disturb, Heidi offline; Grace
     * (WhatsApp, bridged) and the Family group show none; Alice's own Discord bridge is running. Alice herself is in do
     * not disturb until later today.
     */
    private fun presence() {
        val bridgedMember = { addr: String, name: String, net: String, remote: String ->
            """{"addr":"$addr","display_name":"$name","role":"member","read_n":1,"avatar":null,"kind":"bridged","bridged":{"net":"$net","remote":"$remote"}}"""
        }
        fun direct(id: String, addr: String, name: String, at: String, text: String, other: String = member(addr, name, 1, true), extra: String = "") =
            """{"id":"$id","type":"direct","title":null,"host":null,"federation":"off","history":"joined",$extra
                "members":[${member("alice", "Alice", 1, true)},$other],"last_n":1,"created_at":"2026-12-01T10:00:00Z"}""" to "\"$id\":[${msg(id, 1, addr, at, text)}]"
        val convs = listOf(
            direct("c_bob", "bob", "Bob", "18:40", "Can you pick up the kids at 5?"),
            direct("c_charlie", "charlie", "Charlie", "18:31", "On the train, back by 7"),
            direct("c_dave", "dave", "Dave", "17:58", "The sourdough needs another hour"),
            direct("c_erin", "erin", "Erin", "17:20", "Heads down on the report, ping me later"),
            direct("c_heidi", "heidi", "Heidi", "15:02", "See you on Sunday"),
            direct(
                "c_grace", "whatsapp/+447700900123", "Grace", "14:10", "Are you coming to the market tomorrow?",
                other = bridgedMember("whatsapp/+447700900123", "Grace", "whatsapp", "+44 7700 900123"),
                extra = """"tier":"external","features":["reactions","replies","read","files"],"bridges":[{"net":"whatsapp","name":"WhatsApp"}],""",
            ),
            direct(
                "c_ivan", "discord/80351110224678912", "Ivan", "13:05", "gg, rematch tonight?",
                other = bridgedMember("discord/80351110224678912", "Ivan", "discord", "ivan_plays"),
                extra = """"tier":"external","features":["edit","reactions","replies","files"],"bridges":[{"id":"b_discord","net":"discord","name":"Discord"}],""",
            ),
            direct(
                "c_dcbridge", "*discord/alice", "Discord", "09:12", "Logged in to Discord as alice_home.",
                other = """{"addr":"*discord/alice","display_name":"Discord","role":"member","read_n":1,"avatar":null,"kind":"bot"}""",
                extra = """"tier":"external","bridges":[{"id":"b_discord","net":"discord","name":"Discord"}],""",
            ),
        )
        val family = listOf(
            msg("c_family", 1, "charlie", "16:02", "Dinner at ours on Sunday?"),
            msg("c_family", 2, "bob", "16:05", "Yes! I'll bring dessert"),
            msg("c_family", 3, "dave", "16:20", "Sourdough is on"),
            msg("c_family", 4, "alice", "16:30", "Count us in, see you at 6"),
        )
        val familyConv = """{"id":"c_family","type":"group","title":"Family","host":null,"federation":"off","history":"joined",
            "members":[${member("alice", "Alice", 3, true)},${member("bob", "Bob", 3)},${member("charlie", "Charlie", 3)},${member("dave", "Dave", 3)},${member("heidi", "Heidi", 2)}],
            "last_n":4,"created_at":"2026-12-01T10:00:00Z"}"""
        val data = snapshotOf(
            """{"seq":60,"conversations":[${(convs.map { it.first } + familyConv).joinToString(",")}],
               "messages":{${convs.joinToString(",") { it.second }},"c_family":[${family.joinToString(",")}]}}""",
        )
        val chat = chat(home, homeMedia, data = data)
        // Do not disturb until a round half hour a little ahead, so the line says "until 14:30" whenever this runs.
        val now = System.currentTimeMillis()
        val half = 30 * 60 * 1000L
        val until = java.time.Instant.ofEpochMilli((now / half + 3) * half).toString()
        chat.store.applyPresenceSnapshot(
            com.amolven.homewren.core.state.PresenceSnapshot(
                people = listOf(
                    com.amolven.homewren.core.state.PresenceInfo("bob", "online"),
                    com.amolven.homewren.core.state.PresenceInfo("charlie", "online", mobile = true),
                    com.amolven.homewren.core.state.PresenceInfo("dave", "idle"),
                    com.amolven.homewren.core.state.PresenceInfo("erin", "dnd"),
                    com.amolven.homewren.core.state.PresenceInfo("*discord/alice", "online"),
                ),
                me = com.amolven.homewren.core.state.PresenceInfo("alice", "dnd", status = "dnd", until = until),
            ),
        )
        val people = listOf(
            User(addr = "bob", displayName = "Bob"), User(addr = "charlie", displayName = "Charlie"), User(addr = "dave", displayName = "Dave"),
            User(addr = "erin", displayName = "Erin"), User(addr = "heidi", displayName = "Heidi"), User(addr = "helper", displayName = "Helper", kind = "bot"),
            // An older server might still list these: never shown.
            User(addr = "*discord/alice", displayName = "Discord"), User(addr = "discord/80351110224678912", displayName = "Ivan", kind = "bridged"),
        )
        val access = com.amolven.homewren.ui.PreviewBridges(com.amolven.homewren.ui.PreviewBridges.PREVIEW_MINE.map { if (it.net == "discord") it.copy(connected = true) else it })
        val admins = listOf(
            com.amolven.homewren.core.api.AdminUser(addr = "alice", displayName = "Alice", admin = true, reach = "anyone"),
            com.amolven.homewren.core.api.AdminUser(addr = "bob", displayName = "Bob", reach = "anyone"),
            com.amolven.homewren.core.api.AdminUser(addr = "charlie", displayName = "Charlie", reach = "household"),
            com.amolven.homewren.core.api.AdminUser(addr = "helper", displayName = "Helper", reach = "household", kind = "bot"),
            com.amolven.homewren.core.api.AdminUser(addr = "*discord/alice", displayName = "Discord", reach = "anyone"),
        )
        val bobMsg = { chat.store.entry("c_family")!!.message("m_c_family_2")!! }
        for ((suffix, light) in listOf("dark" to false, "light" to true)) {
            shot("android-chat-list-$suffix", light = light) { App(chat) }
            shot("android-chat-topbar-$suffix", light = light) { App(chat, "c_charlie") }
            shot("android-members-$suffix", light = light) { Insets { InfoScreen(chat, nav(), "c_family") } }
            shot("android-new-chat-$suffix", light = light) { Insets { PeopleScreen(chat, nav(), addTo = null, bridges = access, search = { people }) } }
            shot("android-status-picker-$suffix", light = light) {
                App(chat)
                com.amolven.homewren.ui.StatusSheet(com.amolven.homewren.core.state.OwnStatus.Dnd, onDismiss = {}, onPick = { _, _ -> })
            }
            shot("android-status-expiry-$suffix", light = light) {
                App(chat)
                com.amolven.homewren.ui.StatusSheet(com.amolven.homewren.core.state.OwnStatus.Dnd, onDismiss = {}, onPick = { _, _ -> }, initialPick = com.amolven.homewren.core.state.OwnStatus.Dnd)
            }
            shot("android-account-dnd-$suffix", light = light) { Insets { AccountScreen(chat, nav()) } }
            shot("android-status-sharing-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg)) {
                        com.amolven.nilaya.ui.NAppBar("Your status", onBack = {})
                        com.amolven.homewren.ui.StatusSharingContent(
                            com.amolven.homewren.core.state.StatusSharing(
                                enabled = true,
                                connections = listOf(
                                    com.amolven.homewren.core.state.ShareConnection("hfcp", "charlie.example", level = "secure", shared = true),
                                    com.amolven.homewren.core.state.ShareConnection("xmpp", "jabber.example", level = "platform", shared = true),
                                    com.amolven.homewren.core.state.ShareConnection("bridge", "Matrix", net = "matrix", level = "middleman", why = "One chat there has an amber or red lock, and this network shows your status in every chat."),
                                    com.amolven.homewren.core.state.ShareConnection("bridge", "Discord", net = "discord", level = "compromised", why = "Its lock is amber or red."),
                                ),
                            ),
                            onChange = {},
                        )
                    }
                }
            }
            shot("android-bridges-$suffix", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access, onBack = {}, store = chat.store) } }
            shot("android-admin-people-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg)) {
                        com.amolven.nilaya.ui.NAppBar("People's reach", onBack = {})
                        com.amolven.homewren.ui.PeopleReachList(admins, bridgeCount = 3)
                    }
                }
            }
            shot("android-message-actions-$suffix", light = light) {
                App(chat, "c_family")
                MessageActionsSheet(bobMsg(), mine = false, owner = true, myReactions = setOf("❤️"), onDismiss = {}, onReact = {}, onMoreEmoji = {}, onReply = {}, onCopy = {}, onEdit = {}, onDelete = {})
            }
            shot("android-message-actions-own-$suffix", light = light) {
                App(chat, "c_family")
                MessageActionsSheet(
                    chat.store.entry("c_family")!!.message("m_c_family_4")!!, mine = true, owner = true, myReactions = emptySet(),
                    onDismiss = {}, onReact = {}, onMoreEmoji = {}, onReply = {}, onCopy = {}, onEdit = {}, onDelete = {},
                )
            }
            shot("android-admin-bridges-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg)) {
                        com.amolven.nilaya.ui.NAppBar("Bridges on this server", onBack = {})
                        com.amolven.homewren.ui.AdminBridgesList(
                            com.amolven.homewren.ui.PreviewBridges.PREVIEW_MINE.take(2).map { if (it.net == "discord") it.copy(connected = true) else it } +
                                com.amolven.homewren.core.api.Bridge("b_bob", "discord", "Discord", owner = "bob", user = "*discord/bob"),
                        )
                    }
                }
            }
            shot("android-quiet-call-$suffix", light = light) {
                Insets {
                    Column(Modifier.fillMaxSize().background(Nilaya.colors.bg)) {
                        com.amolven.homewren.ui.QuietCallBannerLayout("Bob is calling", video = false, onJoin = {}, onDismiss = {})
                        ConversationsScreen(chat, nav())
                    }
                }
            }
        }
    }

    private fun chats() {
        val chat = chat(home, homeMedia)
        shot("02-chat-family") { App(chat, "c_family") }
        // An unread message: the "1 unread" divider, and the jump-to-latest button as it shows when scrolled up.
        shot("02d-chat-unread-jump") { Insets { ChatScreen(chat, nav(), "c_charlie", null, jumpOpen = true) } }
        shot("01-chats-green-lock") { App(chat) }
        shot("01b-chats-light", light = true) { App(chat) }
        shot("01c-chats-360dp", width = 360) { App(chat) }
        shot("01d-chats-480dp-light", width = 480, light = true) { App(chat) }
        shot("02b-chat-family-light", light = true) { App(chat, "c_family") }
        shot("02c-chat-family-360dp", width = 360) { App(chat, "c_family") }
    }

    /** An external XMPP chat: the header's mark, the notice, what's gated, its info screen. */
    private fun external() {
        val chat = chat(home, homeMedia)
        shot("21-chat-external-xmpp") { App(chat, "c_frank") }
        shot("21b-chat-external-xmpp-light", light = true) { App(chat, "c_frank") }
        shot("22-chat-external-notice-open") { Insets { ChatScreen(chat, nav(), "c_frank", null, noticeOpen = true) } }
        shot("22b-chat-external-notice-open-light", light = true) { Insets { ChatScreen(chat, nav(), "c_frank", null, noticeOpen = true) } }
        shot("23-info-external") { Insets { InfoScreen(chat, nav(), "c_frank") } }
        // Chat marks, in both themes: the list, Frank on XMPP, a mixed group, a red bridged chat, an amber chat.
        val marked = chat(home, homeMedia, data = marks)
        for ((name, light) in listOf("" to false, "-light" to true)) {
            shot("70-marks-list$name", light = light) { App(marked) }
            shot("71-marks-xmpp$name", light = light) { App(marked, "c_frank") }
            shot("72-marks-group$name", light = light) { App(marked, "c_hike") }
            shot("73-marks-bridged-red$name", light = light) { App(marked, "c_grace") }
            shot("74-marks-amber$name", light = light) { App(marked, "c_erin") }
            // Secure, but Grace's older server lacks features: your bubbles slightly discoloured.
            shot("75-marks-reduced$name", light = light) { App(chat(home, homeMedia, data = levels), "c_paired") }
        }
    }

    /** The conversation lock's five levels: each chat's header with its sheet, and the five side by side. */
    private fun lockLevels() {
        val chat = chat(home, homeMedia, data = levels)
        val shots = listOf("1-local" to "c_local", "2-secure" to "c_paired", "3-platform" to "c_frank", "4-middleman" to "c_cousins", "5-compromised" to "c_old")
        for ((name, id) in shots) {
            val conv = chat.store.entry(id)!!.info
            shot("30-lock-$name") { Sheet({ App(chat, id) }, levels = true, compromised = name == "5-compromised") { ConvSecurityContent(conv, chat.security()) } }
        }
        shot("30-lock-3-platform-light", light = true) { Sheet({ App(chat, "c_frank") }, levels = true) { ConvSecurityContent(chat.store.entry("c_frank")!!.info, chat.security()) } }
        shot("31-lock-levels") { Insets { LockLevelsScreen(nav()) } }
        shot("31b-lock-levels-light", light = true) { Insets { LockLevelsScreen(nav()) } }
        shot("32-older-server-notice-open") { Insets { ChatScreen(chat, nav(), "c_paired", null, noticeOpen = true) } }
        // The account's amber connection outranks a local chat's dark green; its own words explain it.
        val amber = chat(tailnet, "wss://house.tail0c3a.ts.net:7443", data = levels)
        acknowledge(amber)
        shot("30-lock-4b-middleman-account") { Sheet({ App(amber, "c_local") }) { ConvSecurityContent(amber.store.entry("c_local")!!.info, amber.security()) } }
    }

    private fun states() {
        val out = signedOut()
        shot("16-signin") { App(out) }
        shot("16b-signin-light", light = true) { App(out) }

        val none = chat(home, homeMedia, data = snapshotOf("""{"seq":1,"conversations":[],"messages":{}}"""))
        shot("17-chats-empty") { App(none) }

        val fresh = chat(
            home, homeMedia,
            data = snapshotOf(
                """{"seq":2,"conversations":[{"id":"c_dave","type":"direct","title":null,"host":null,"federation":"off","history":"joined",
                   "members":[${member("alice", "Alice", 0, true)},${member("dave", "Dave", 0, true)}],"last_n":0,"created_at":"2026-12-14T10:00:00Z"}],
                   "messages":{"c_dave":[]}}""",
            ),
        )
        shot("18-chat-empty") { App(fresh, "c_dave") }
        shot("18b-chat-empty-light", light = true) { App(fresh, "c_dave") }

        val loading = chat(home, homeMedia, data = null, conn = ConnState.Connecting)
        shot("19-chats-loading") { Still { App(loading) } }

        val offline = chat(home, homeMedia, conn = ConnState.Offline)
        shot("20-chats-offline", waitMs = 2_300) { App(offline) }
    }

    private fun lockSheets() {
        val green = chat(home, homeMedia)
        shot("03-lock-sheet-green") { Sheet({ App(green) }) { SecurityContent(green.security()!!) } }

        val amber = chat(tailnet, "wss://house.tail0c3a.ts.net:7443")
        // The first time the app sees the tunnel, it explains it once (ThirdPartyWarningOnce); after that, the lock.
        shot("04b-chats-amber-first-time") { App(amber) }
        acknowledge(amber)
        shot("04-chats-amber-lock") { App(amber) }
        shot("05-lock-sheet-amber") { Sheet({ App(amber) }) { SecurityContent(amber.security()!!, readMoreOpen = true) } }
        // The warnings first: signing out (for the sign-in screen behind) clears them from the one Chat.
        val warnings = amber.thirdPartyWarnings
        val out = signedOut()
        // As ThirdPartyWarningDialog opens it, with Read more open.
        shot("16d-signin-account") { SignInScreen(out, accountFor = "chat.alice.home") }
        shot("16e-signin-account-light", light = true) { SignInScreen(out, accountFor = "chat.alice.home") }
        shot("06-signin-amber-dialog") {
            SignInScreen(out, accountFor = "house.tail0c3a.ts.net:8443")
            NDialog(onDismiss = {}) { ThirdPartyWarningBody(warnings, onDismiss = {}, onContinue = {}, readMoreOpen = true) }
        }
        shot("06b-signin-amber-dialog-font130-360dp", width = 360, fontScale = 1.3f, light = true) {
            SignInScreen(out, accountFor = "house.tail0c3a.ts.net:8443")
            NDialog(onDismiss = {}) { ThirdPartyWarningBody(warnings, onDismiss = {}, onContinue = {}, readMoreOpen = false) }
        }
        shot("16c-signin-keyboard-font130-3button-light", device = s22, fontScale = 1.3f, light = true, keyboard = 290) { App(out) }
    }

    private fun refusal() {
        val red = chat("https://chat.example-cloud-proxy.net", homeMedia, refusal = "The server refused the connection: a request arrived through a listed proxy (transport.third_party).")
        shot("07-refused-red") { App(red) }
        shot("07b-refused-red-light", light = true) { App(red) }
        shot("08-lock-sheet-red") { Sheet({ App(red) }) { SecurityContent(red.security()!!) } }
    }

    private fun calls() {
        val lock: @Composable () -> Unit = { LockPill(LockState.Secure) }
        shot("09-call-incoming", call = true) {
            IncomingLayout(
                name = "Charlie", subtitle = "Video call", video = true,
                avatar = { PersonAvatar("Charlie", null, null, size = 120.dp) }, lock = lock, onDecline = {}, onAnswer = {},
            )
        }
        shot("10-call-video", call = true) { OneToOne(video = true, controls = true, lock = lock) }
        shot("10b-call-video-controls-hidden", call = true) { OneToOne(video = true, controls = false, lock = lock) }
        shot("11-call-voice", call = true) { OneToOne(video = false, controls = true, lock = lock) }
        shot("11b-call-voice-light-phone", call = true, light = true) { OneToOne(video = false, controls = true, lock = lock) }
        shot("11c-call-voice-360dp", call = true, width = 360) { OneToOne(video = false, controls = true, lock = lock) }
        shot("12-call-audio-route", call = true) {
            OneToOne(video = false, controls = true, lock = lock)
            SheetOverlay(onDismiss = {}) {
                val routes = listOf(
                    AudioRoute(NIcons.Phone, "Phone", "Hold the phone to your ear"),
                    AudioRoute(NIcons.Speaker, "Speaker", "Loudspeaker"),
                    AudioRoute(NIcons.Bluetooth, "Pixel Buds Pro", "Bluetooth headset"),
                )
                AudioRoutes(routes, selected = 2, onPick = {})
            }
        }
        shot("13-call-group-amber", call = true) { Group(lock = { LockPill(LockState.ThirdParty) }) }
        shot("09b-call-incoming-voice-3button", call = true, device = s22) {
            IncomingLayout(
                name = "Charlie", subtitle = "Voice call", video = false,
                avatar = { PersonAvatar("Charlie", null, null, size = 120.dp) }, lock = lock, onDecline = {}, onAnswer = {}, onReply = {},
            )
        }
        shot("09c-call-quick-replies", call = true) {
            IncomingLayout(
                name = "Charlie", subtitle = "Voice call", video = false,
                avatar = { PersonAvatar("Charlie", null, null, size = 120.dp) }, lock = lock, onDecline = {}, onAnswer = {}, onReply = {},
            )
            com.amolven.homewren.calls.QuickReplies(onDismiss = {}, onPick = {}, onWrite = {})
        }
        shot("10c-call-video-font130-360dp-3button", call = true, device = s22, width = 360, fontScale = 1.3f) { OneToOne(video = true, controls = true, lock = lock) }
        shot("13b-call-group-3button", call = true, device = s22) { Group(lock = lock) }
        shot("14b-call-failed-font130-360dp", width = 360, fontScale = 1.3f, call = true) {
            CallEndedLayout("Charlie", "Couldn't connect the call: this phone's sound or camera didn't start; try again, or restart the phone",
                avatar = { PersonAvatar("Charlie", null, null, size = 128.dp) }, onCallAgain = {}, onMessage = {}, onClose = {})
        }
        shot("14-call-ended", call = true) { CallEndedLayout("Charlie", "Call ended · 2:14", avatar = { PersonAvatar("Charlie", null, null, size = 128.dp) }, onCallAgain = {}, onMessage = {}, onClose = {}) }
    }

    private fun minimisedCall() {
        val chat = chat(home, homeMedia)
        val bar: @Composable () -> Unit = { CallBarLayout("Charlie", "0:42", video = false, onClick = {}) }
        shot("15-chat-minimised-call-bar") {
            androidx.compose.runtime.CompositionLocalProvider(com.amolven.homewren.ui.LocalCallBar provides bar) { Insets { ChatScreen(chat, nav(), "c_charlie", null) } }
        }
        shot("15b-chat-minimised-call-bar-light", light = true) {
            androidx.compose.runtime.CompositionLocalProvider(com.amolven.homewren.ui.LocalCallBar provides bar) { Insets { ChatScreen(chat, nav(), "c_charlie", null) } }
        }
    }

    // ------------------------------------------------------------------ what a real phone adds

    /** A message at any time ([iso]: "2026-12-11T09:30"), optionally a reply, with reactions and an edit. */
    private fun msgAt(conv: String, n: Int, from: String, iso: String, text: String, replyTo: String? = null, reactions: String = "{}", edited: Boolean = false) =
        """{"id":"m_${conv}_$n","conv":"$conv","n":$n,"from":{"addr":"$from","device":"d_$from"},"ts":{"recv":"$iso:00Z"},
           "type":"msg.text","body":{"text":"$text"},"reply_to":${replyTo?.let { "\"$it\"" } ?: "null"},"persist":true,"origin":null,
           "edited":$edited,"deleted":false,"reactions":$reactions}"""

    /**
     * A household that has been using the app for a while: fourteen chats, long previews and titles, two-digit and
     * three-digit unread counts, an untitled group named after its members, and a busy chat with a reply, reactions
     * and an edit.
     */
    private val busy: SyncSnapshot by lazy {
        val people = listOf("bob" to "Bob", "charlie" to "Charlie", "dave" to "Dave", "erin" to "Erin", "frank" to "Frank", "grace" to "Grace",
            "heidi" to "Heidi", "ivan" to "Ivan", "judy" to "Judy", "mallory" to "Mallory", "niaj" to "Niaj", "olivia" to "Olivia")
        data class C(val id: String, val title: String?, val with: List<String>, val msgs: List<String>, val read: Int)
        val day = listOf("2026-12-14", "2026-12-13", "2026-12-11", "2026-12-02", "2026-11-20")
        val bobMsgs = listOf(
            msgAt("c_b", 1, "bob", "2026-12-14T07:58", "Morning! Are we still on for the school run tomorrow, or did Charlie swap with you?"),
            msgAt("c_b", 2, "alice", "2026-12-14T08:03", "Still on. I'll be outside at 8:15, text me if you're running late"),
            msgAt("c_b", 3, "bob", "2026-12-14T08:04", "Perfect, thanks", replyTo = "m_c_b_2", reactions = "{\"👍\":[\"alice\"],\"❤️\":[\"alice\",\"bob\"]}"),
            msgAt("c_b", 4, "alice", "2026-12-14T08:10", "Also: the permission slip for the museum trip needs signing tonight. It's in the blue folder on the hall table.", edited = true),
            msgAt("c_b", 5, "bob", "2026-12-14T08:12", "On it 👌"),
        )
        val convs = listOf(
            C("c_b", null, listOf("bob"), bobMsgs, 5),
            C("c_g1", "Family", listOf("bob", "charlie", "dave"), (1..3).map { msgAt("c_g1", 125 + it, "charlie", "${day[0]}T07:4$it", "Photos from the weekend are up, have a look when you get a minute") }, 0),
            C("c_c", null, listOf("charlie"), listOf(msgAt("c_c", 1, "charlie", "${day[0]}T07:30", "Can you call me back when you're free? It's about Saturday")), 0),
            C("c_g2", null, listOf("bob", "charlie", "dave", "erin", "grace", "heidi"), listOf(msgAt("c_g2", 1, "erin", "${day[0]}T06:55", "Who's bringing the projector for the film night? I can do snacks")), 1),
            C("c_d", null, listOf("dave"), listOf(msgAt("c_d", 1, "alice", "${day[1]}T21:15", "Night! Thanks for today")), 1),
            C("c_g3", "Book club: the very long-named winter reading circle", listOf("erin", "grace", "judy"), (1..12).map { msgAt("c_g3", it, "judy", "${day[1]}T19:0${it % 10}", "Chapter $it thoughts: I did not see that ending coming at all, did you?") }, 0),
            C("c_e", null, listOf("erin"), listOf(msgAt("c_e", 1, "erin", "${day[2]}T12:00", "Thanks!")), 1),
            C("c_f", null, listOf("frank"), listOf(msgAt("c_f", 1, "frank", "${day[2]}T10:00", "The plumber says Thursday between 9 and 12, does that work for everyone in the house?")), 1),
            C("c_gr", null, listOf("grace"), listOf(msgAt("c_gr", 1, "alice", "${day[3]}T18:00", "Happy birthday!! 🎉🎂")), 1),
            C("c_h", null, listOf("heidi"), listOf(msgAt("c_h", 1, "heidi", "${day[3]}T09:00", "See you there")), 1),
            C("c_i", null, listOf("ivan"), listOf(msgAt("c_i", 1, "ivan", "${day[4]}T16:00", "OK")), 1),
            C("c_j", null, listOf("judy"), listOf(msgAt("c_j", 1, "alice", "${day[4]}T15:00", "Sounds good")), 1),
            C("c_m", null, listOf("mallory"), listOf(msgAt("c_m", 1, "mallory", "${day[4]}T14:00", "Got it")), 1),
            C("c_o", null, listOf("olivia", "niaj"), listOf(msgAt("c_o", 1, "niaj", "${day[4]}T13:00", "Car share for the concert?")), 1),
        )
        val names = people.toMap()
        val json = convs.joinToString(",") { c ->
            val last = c.msgs.size.let { if (c.id == "c_g1") 128 else it }
            val group = c.with.size > 1 || c.title != null
            val members = (listOf(member("alice", "Alice", if (c.read == 0) 0 else last, true)) + c.with.map { member(it, names.getValue(it), last) }).joinToString(",")
            """{"id":"${c.id}","type":"${if (group) "group" else "direct"}","title":${c.title?.let { "\"$it\"" } ?: "null"},"host":null,"federation":"off",
               "history":"joined","members":[$members],"last_n":$last,"unread":${if (c.read == 0) (if (c.id == "c_g1") 128 else c.msgs.size) else 0},
               "created_at":"2026-11-01T10:00:00Z"}"""
        }
        val msgs = convs.joinToString(",") { c -> "\"${c.id}\":[${c.msgs.joinToString(",")}]" }
        snapshotOf("""{"seq":200,"conversations":[$json],"messages":{$msgs}}""")
    }

    /**
     * What the renders above never showed: the phone's font size and display size, three-button navigation, a busy
     * account, the sheets and dialogs as real windows, the keyboard, a test-mode server, the photo viewer and the
     * screens behind the chat list.
     */
    private fun phones() {
        val chat = chat(home, homeMedia)
        // Three-button navigation (Samsung's default) on an S22-class phone.
        shot("40-chats-3button", device = s22) { App(chat) }
        shot("40b-chats-3button-light", device = s22, light = true) { App(chat) }
        shot("40c-chat-family-3button", device = s22) { App(chat, "c_family") }
        shot("40d-chat-family-3button-light", device = s22, light = true) { App(chat, "c_family") }
        shot("40e-lock-sheet-3button-light", device = s22, light = true) { Sheet({ App(chat) }) { SecurityContent(chat.security()!!) } }
        val bob = { chat.store.entry("c_family")!!.message("m_c_family_2")!! }
        shot("40f-message-actions-3button-light", device = s22, light = true) {
            App(chat, "c_family")
            MessageActionsSheet(bob(), mine = false, owner = true, myReactions = setOf("❤️"), onDismiss = {}, onReact = {}, onMoreEmoji = {}, onReply = {}, onCopy = {}, onEdit = {}, onDelete = {})
        }
        shot("40g-delete-dialog-3button", device = s22) { App(chat, "c_family"); DeleteDialog(onDismiss = {}, onConfirm = {}) }

        // The phone's font size (Settings › Display › Font size) and display size.
        shot("41-chats-font130-360dp", width = 360, fontScale = 1.3f) { App(chat) }
        shot("41b-chat-family-font130-360dp", width = 360, fontScale = 1.3f) { App(chat, "c_family") }
        shot("41c-chat-external-font130-3button", device = s22, fontScale = 1.3f) { App(chat, "c_frank") }
        shot("41d-message-actions-font130-360dp", width = 360, fontScale = 1.3f) {
            App(chat, "c_family")
            MessageActionsSheet(bob(), mine = false, owner = true, myReactions = emptySet(), onDismiss = {}, onReact = {}, onMoreEmoji = {}, onReply = {}, onCopy = {}, onEdit = {}, onDelete = {})
        }
        shot("41h-message-actions-320dp-font115", width = 320, fontScale = 1.15f) {
            App(chat, "c_family")
            MessageActionsSheet(bob(), mine = false, owner = true, myReactions = setOf("👍"), onDismiss = {}, onReact = {}, onMoreEmoji = {}, onReply = {}, onCopy = {}, onEdit = {}, onDelete = {})
        }
        shot("41e-delete-dialog-font130-360dp-light", width = 360, fontScale = 1.3f, light = true) { App(chat, "c_family"); DeleteDialog(onDismiss = {}, onConfirm = {}) }
        shot("41f-call-voice-font130-360dp", width = 360, fontScale = 1.3f, call = true) {
            OneToOne(video = false, controls = true, lock = { LockPill(LockState.Secure) })
        }
        shot("41g-call-incoming-font130-360dp", width = 360, fontScale = 1.3f, call = true) {
            IncomingLayout(
                name = "Charlie", subtitle = "Video call", video = true,
                avatar = { PersonAvatar("Charlie", null, null, size = 120.dp) }, lock = { LockPill(LockState.Secure) }, onDecline = {}, onAnswer = {},
            )
        }
        shot("42-chat-family-320dp-font115", width = 320, fontScale = 1.15f) { App(chat, "c_family") }
        shot("42b-chat-family-font085", fontScale = 0.85f) { App(chat, "c_family") }

        // A busy account.
        val many = chat(home, homeMedia, data = busy)
        shot("43-chats-many-3button", device = s22) { App(many) }
        shot("43b-chats-many-font115-light", fontScale = 1.15f, light = true) { App(many) }
        shot("43c-chat-busy-3button", device = s22) { App(many, "c_b") }

        // The keyboard open: a draft in the composer, and a dialog with a text field.
        many.store.entry("c_b")!!.draft = "Running late, save me a seat! Can someone bring the board games too?"
        shot("44-chat-keyboard-3button", device = s22, keyboard = 290) { App(many, "c_b") }
        shot("44b-chat-keyboard-light", light = true, keyboard = 280) { App(many, "c_b") }
        shot("44c-emoji-dialog-keyboard-3button", device = s22, keyboard = 290) { App(many, "c_b"); EmojiDialog(onDismiss = {}, onPick = {}) }
        many.store.entry("c_b")!!.draft = ""

        // A test-mode server on the LAN (TESTING_ON_PHONE option (a)): plain http, so red, with its banner.
        val lan = chat("http://192.168.0.42:8080", "ws://192.168.0.42:7880")
        shot("48-chats-test-mode-3button", device = s22) { App(lan) }
        shot("48b-chat-test-mode-font130-3button", device = s22, fontScale = 1.3f) { App(lan, "c_family") }
        check(lan.security()!!.state == LockState.NotSecure && !lan.security()!!.testModeWaived) { "a LAN test-mode server stays red" }

        // The same test-mode server reached through adb reverse (TESTING_ON_PHONE, the USB cable option): loopback, so it shows
        // like a secure connection, without the banner (spec §5.4's loopback test-mode display exception).
        val loop = chat("http://localhost:8080", "ws://localhost:7881")
        check(loop.security()!!.state == LockState.Secure && loop.security()!!.testModeWaived) { "a loopback test-mode server is green" }
        shot("48c-chats-test-mode-loopback-3button", device = s22) { App(loop) }
        shot("48d-chat-test-mode-loopback-3button", device = s22) { App(loop, "c_family") }
        shot("48e-lock-sheet-loopback-light", device = s22, light = true) { Sheet({ App(loop) }) { SecurityContent(loop.security()!!) } }

        // The photo viewer, over a chat in a light phone.
        val photo = com.amolven.homewren.core.api.FileRef(id = "f_1", mime = "image/jpeg", name = "IMG_2041.jpg", w = 4000, h = 3000, url = "file:///nonexistent/IMG_2041.jpg")
        shot("49-photo-viewer-light", light = true) { App(chat, "c_family"); ImageViewer(photo, onDismiss = {}, title = "Erin", subtitle = "Yesterday, 6:14 PM", caption = "First loaf out of the new oven", onReply = {}, onReact = {}) }

        // The screens behind the chat list (the one Chat is signed in again to the household's server).
        val home = chat(home, homeMedia)
        shot("50-account-3button-light", device = s22, light = true) { Insets { AccountScreen(home, nav()) } }
        shot("51-search", device = s22) { Insets { SearchScreen(home, nav()) } }
        shot("52-info-family-3button", device = s22) { Insets { InfoScreen(home, nav(), "c_family") } }
        shot("52b-info-family-light", light = true) { Insets { InfoScreen(home, nav(), "c_family", onCall = {}) } }
        shot("50b-settings", device = s22) { Insets { AccountScreen(home, nav()) } }
        // New chat, and the protocol picker's states with its fake data source (the real lookup API doesn't exist yet).
        shot("60-new-chat") { Insets { PeopleScreen(home, nav(), addTo = null) } }
        val never = com.amolven.homewren.ui.ReachLookup { kotlinx.coroutines.awaitCancellation() }
        shot("61-proto-lookup") { Still { Insets { PeopleScreen(home, nav(), null, lookup = never, initialQuery = "dave@example.com") } } }
        shot("61b-proto-choose") { Insets { PeopleScreen(home, nav(), null, lookup = com.amolven.homewren.ui.PreviewReach, initialQuery = "dave@example.com") } }
        shot("61b-proto-choose-light", light = true) { Insets { PeopleScreen(home, nav(), null, lookup = com.amolven.homewren.ui.PreviewReach, initialQuery = "dave@example.com") } }
        shot("61c-proto-paired") { Insets { PeopleScreen(home, nav(), null, lookup = com.amolven.homewren.ui.PreviewReach, initialQuery = "dave@charlie.example") } }
        shot("61d-proto-single") { Insets { PeopleScreen(home, nav(), null, lookup = com.amolven.homewren.ui.PreviewReach, initialQuery = "frank@jabber.org") } }
        shot("61e-proto-none") { Insets { PeopleScreen(home, nav(), null, lookup = com.amolven.homewren.ui.PreviewReach, initialQuery = "dave@example.net") } }
        shot("61f-proto-error") { Insets { PeopleScreen(home, nav(), null, lookup = com.amolven.homewren.ui.PreviewReach, initialQuery = "dave@example.org") } }
        // Adding someone from a paired server to a group: the same picker, HFCP only, "Add to group".
        shot("61g-proto-add-to-group") { Insets { PeopleScreen(home, nav(), "c_family", lookup = com.amolven.homewren.ui.PreviewReach, initialQuery = "dave@charlie.example") } }
        // Message requests waiting (§6.10): the row above the chats.
        fun request(id: String, addr: String, name: String, network: String?) = com.amolven.homewren.core.api.RequestInfo(
            conv = com.amolven.homewren.core.api.Conversation(id = id, type = "direct", tier = if (network != null) "external" else "hfcp"),
            from = com.amolven.homewren.core.api.RequestFrom(addr, name, network), count = 2,
        )
        home.store.setRequests(listOf(request("c_req1", "erin@chat.erin.example", "Erin", null), request("c_req2", "grace@jabber.org", "Grace", "xmpp")))
        shot("62-chats-requests") { App(home) }
        shot("62b-chats-requests-light", light = true) { App(home) }
        home.store.setRequests(emptyList())
    }

    /** Polls and lists (§6.5), pins (§6.14), send later (§7.1), children's accounts (§6.13) and account limits (§6.15). */
    private fun cards() {
        val all = """"features":["edit","delete","reactions","replies","read","files","shared_history","ephemeral","calls","bots","polls","lists","pins","later"],"""
        fun card(n: Int, from: String, at: String, type: String, body: String) =
            """{"id":"m_c_family_$n","conv":"c_family","n":$n,"from":{"addr":"$from","device":"d_$from"},"ts":{"recv":"2026-12-14T$at:00Z"},"type":"$type","fallback":"Poll: where do we eat?",$body}"""
        val poll = """"poll":{"question":"Where do we eat on Saturday?","options":[{"text":"The Thai place by the station","votes":["bob","charlie"]},{"text":"Pizza at home","votes":["alice"]},{"text":"Dave cooks","votes":[]}],"multiple":false,"closed":false}"""
        val closed = """"poll":{"question":"Movie night?","options":[{"text":"Friday","votes":["alice","bob","charlie","dave"]},{"text":"Sunday","votes":["bob"]}],"multiple":true,"closed":true}"""
        val list = """"list":{"title":"Shopping","items":[{"id":"a","text":"Milk","done":true},{"id":"b","text":"Eggs, the big box if they have it","done":false},{"id":"c","text":"Bread","done":false}]}"""
        fun family(extra: String = all, pins: String = """"pins":["m_c_family_1","m_c_family_4"],""") = """{"id":"c_family","type":"group","title":"Family","host":null,"federation":"off","history":"joined",$extra$pins
            "members":[${member("alice", "Alice", 5, true)},${member("bob", "Bob", 5)},${member("charlie", "Charlie", 5)},${member("dave", "Dave", 3)}],"last_n":5,"created_at":"2026-12-01T10:00:00Z"}"""
        val msgs = listOf(
            msg("c_family", 1, "bob", "15:40", "The Wi-Fi password is correct-horse-battery"), card(2, "alice", "15:55", "msg.poll", closed), card(3, "bob", "16:02", "msg.poll", poll),
            msg("c_family", 4, "charlie", "16:05", "Grandma's train gets in at 17:42 on Friday"), card(5, "alice", "16:20", "msg.list", list),
        )
        val grandma = """{"id":"c_dave","type":"direct","title":null,"host":null,"tier":"hfcp","federation":"on","history":"joined",$all"members":[${member("alice", "Alice", 1, true)},{"addr":"dave@d.example","display_name":"Dave","role":"member","read_n":1,"avatar":null,"network":"hfcp","trust":"paired"}],"last_n":1,"created_at":"2026-12-01T10:00:00Z"}"""
        fun data(f: String = family()) = snapshotOf("""{"seq":60,"conversations":[$f,$grandma],"messages":{"c_family":[${msgs.joinToString(",")}],"c_dave":[${msg("c_dave", 1, "dave@d.example", "14:10", "See you at practice")}]}}""")
        val chat = chat(home, homeMedia, data = data())
        for ((suffix, light) in listOf("dark" to false, "light" to true)) shot("cards-chat-$suffix", light = light, device = pixel7.copy(height = 1100, dpi = 280)) { App(chat, "c_family") }
        shot("cards-chat-font200", device = pixel7.copy(height = 1500, dpi = 280), fontScale = 2f) { App(chat, "c_family") }

        // Bots: buttons, an answer to a command, what is offered while typing, the command's form.
        val bot = """"from":{"addr":"chores","device":"d_chores"},"type":"msg.text""""
        val withBot = snapshotOf("""{"seq":60,"conversations":[{"id":"c_family","type":"group","title":"Family","host":null,"federation":"off","history":"joined",$all
            "members":[${member("alice", "Alice", 3, true)},${member("bob", "Bob", 3)},{"addr":"chores","display_name":"Chores","role":"member","read_n":3,"kind":"bot"}],"last_n":3,"created_at":"2026-12-01T10:00:00Z"}],
            "messages":{"c_family":[${msg("c_family", 1, "bob", "15:40", "Whose turn is it?")},
            {"id":"m_c_family_2","conv":"c_family","n":2,$bot,"ts":{"recv":"2026-12-14T15:41:00Z"},"body":{"text":"Monday: Grace does the dishes, Bob takes the bins out."},"interaction":{"id":"i_1","by":"bob","command":"chores"},
             "actions":[{"id":"done","label":"Done","style":"primary"},{"id":"swap","label":"Swap with someone"},{"id":"skip","label":"Skip this week","style":"danger"}]}]}}""")
        val chores = chat(home, homeMedia, data = withBot)
        chores.store.addInteraction(com.amolven.homewren.core.api.Interaction("k1", "c_family", "chores", state = com.amolven.homewren.core.api.Interaction.State.Silent))
        for ((suffix, light) in listOf("dark" to false, "light" to true)) shot("cards-bot-$suffix", light = light) { App(chores, "c_family") }
        val chores2 = chat(home, homeMedia, data = withBot)
        chores2.store.entry("c_family")!!.draft = "Thanks @"
        shot("cards-mention-light", light = true) { App(chores2, "c_family") }
        val command = com.amolven.homewren.core.api.BotCommand("chores", "chores", "Who does what", listOf(
            com.amolven.homewren.core.api.CommandOption("day", "Which day", required = true), com.amolven.homewren.core.api.CommandOption("who", "Only this person", "user"), com.amolven.homewren.core.api.CommandOption("all", "Also what is done", "boolean"),
        ))
        shot("cards-command-dark") { App(chores, "c_family"); com.amolven.homewren.ui.CommandDialog(command, "Chores", listOf("alice" to "Alice", "bob" to "Bob"), "home", {}) { _, _ -> } }

        // Send later: the line above the message box, the list, the dialogs.
        fun iso(hours: Int) = kotlinx.datetime.Instant.fromEpochMilliseconds((System.currentTimeMillis() / 3_600_000 + hours) * 3_600_000).toString()
        fun later(id: String, hours: Int, text: String, state: String = "waiting", error: String? = null, file: String? = null) = com.amolven.homewren.core.api.Later(
            id, "c_family", iso(hours), state, error, body = com.amolven.homewren.core.api.Body(text), files = listOfNotNull(file?.let { com.amolven.homewren.core.api.FileRef(id = "f1", name = it) }),
        )
        val waiting = listOf(later("l1", 20, "Happy birthday, Charlie!"), later("l2", 90, "Tickets for tonight", file = "tickets.pdf"), later("l3", -30, "Bins out!", "failed", "You are not in this chat any more."))
        chat.store.setLater(waiting.take(1))
        shot("cards-later-line-dark") { App(chat, "c_family") }
        shot("cards-later-list-light", light = true) { App(chat, "c_family"); com.amolven.homewren.ui.LaterSheet(waiting, {}, {}, {}, {}) }
        shot("cards-later-new-dark") { App(chat, "c_family"); com.amolven.homewren.ui.LaterDialog("home", "Happy birthday, Charlie!", onDismiss = {}) { _, _, _ -> } }
        shot("cards-poll-new-light", light = true, keyboard = 300) { App(chat, "c_family"); com.amolven.homewren.ui.NewPollDialog("home", {}) { _, _, _, _ -> } }
        shot("cards-poll-new-dark") { App(chat, "c_family"); com.amolven.homewren.ui.NewPollDialog("home", {}) { _, _, _, _ -> } }
        shot("cards-list-new-dark") { App(chat, "c_family"); com.amolven.homewren.ui.NewListDialog("home", {}) { _, _, _ -> } }
        val pinned = listOf(com.amolven.homewren.ui.PinnedView("1", "Bob", "15:40", "The Wi-Fi password is correct-horse-battery"), com.amolven.homewren.ui.PinnedView("2", "Charlie", "16:05", "Grandma's train gets in at 17:42 on Friday"))
        shot("cards-pins-light", light = true) { App(chat, "c_family"); com.amolven.homewren.ui.PinsSheet(pinned, {}, {}, {}) }
        chat.store.setLater(emptyList())

        // Children's accounts: Alice is Grace's guardian.
        val grace = Hfcp.json.decodeFromString(
            com.amolven.homewren.core.api.Child.serializer(),
            """{"addr":"grace","display_name":"Grace","stage":"approved","rules":{"new_people":"guardians","group_people":true,"paired":false,"links":false,"calls":"close","files":"everyone"},
               "quiet":{"hours":{"from":"21:00","to":"07:00","weekend":{"from":"22:00","to":"08:00"}},"time_zone":"UTC","now":true,"until":"2026-12-15T07:00:00Z"},
               "guardians":[{"addr":"alice","display_name":"Alice"},{"addr":"bob","display_name":"Bob"}],"mine":true,
               "people":[{"addr":"heidi@h.example","display_name":"Heidi","network":"hfcp","state":"approved","trusted":true},{"addr":"dave@d.example","display_name":"Dave","network":"hfcp","state":"approved"},
                         {"addr":"xmpp:ivan@jabber.org","display_name":"Ivan","network":"xmpp","state":"blocked","decided_by":{"addr":"alice","display_name":"Alice"}},{"addr":"judy@j.example","display_name":"Judy","network":"hfcp","state":"asked"}],
               "groups":[],"waiting":1,"trust_removed":null,
               "log":[{"at":"2026-12-14T16:00:00Z","by":{"addr":"alice","display_name":"Alice"},"what":"rules","data":{"calls":"close"}},{"at":"2026-12-13T18:20:00Z","by":{"addr":"bob","display_name":"Bob"},"what":"person","data":{"addr":"dave@d.example","name":"Dave","state":"approved"}},
                      {"at":"2026-12-13T18:00:00Z","by":{"addr":"alice","display_name":"Alice"},"what":"quiet","data":{"quiet":{"from":"21:00","to":"07:00"}}},{"at":"2026-12-12T10:00:00Z","by":{"addr":"alice","display_name":"Alice"},"what":"stage","data":{"stage":"approved"}},{"at":"2026-12-12T10:00:00Z","by":{"addr":"alice","display_name":"Alice"},"what":"marked","data":{"stage":"family"}}]}""",
        )
        fun who(addr: String, name: String, net: String? = null) = com.amolven.homewren.core.api.ChildContact(addr, name, net)
        val asks = listOf(
            com.amolven.homewren.core.api.Approval(who("grace", "Grace"), people = listOf(who("judy@j.example", "Judy", "hfcp")), askedBy = who("grace", "Grace")),
            com.amolven.homewren.core.api.Approval(who("grace", "Grace"), "group", "c_chess", "Chess club", listOf(who("erin@school.example", "Erin", "hfcp"), who("xmpp:frank@jabber.org", "Frank", "xmpp"))),
            com.amolven.homewren.core.api.Approval(who("grace", "Grace"), "trusted", people = listOf(who("bob", "Bob")), askedBy = who("grace", "Grace")),
        )
        chat.store.setChildren(listOf(grace), asks, null)
        shot("cards-approvals-row-dark") { App(chat) }
        val none = com.amolven.homewren.ui.ChildActions(null, "home", kotlinx.coroutines.MainScope())
        @Composable fun page(title: String, content: @Composable () -> Unit) = Insets {
            Column(Modifier.fillMaxSize().background(Nilaya.colors.bg).verticalScroll(rememberScrollState())) {
                com.amolven.nilaya.ui.NAppBar(title, onBack = {})
                content()
            }
        }
        for ((suffix, light) in listOf("dark" to false, "light" to true)) {
            shot("cards-approvals-$suffix", light = light) { page("Approvals") { com.amolven.homewren.ui.ApprovalsPage(asks, none) } }
            shot("cards-child-$suffix", light = light, device = pixel7.copy(height = 2300, dpi = 280)) { page("Children") { com.amolven.homewren.ui.ChildrenPage(listOf(grace, grace.copy(addr = "ivan", displayName = "Ivan")), asks.take(1), none) } }
        }
        val removed = com.amolven.homewren.core.api.TrustRemoved("heidi@h.example", "Heidi", who("bob", "Bob"), "2026-12-14T16:00:00Z")
        val mine = grace.copy(people = grace.people.filter { !it.trusted }, trustRemoved = removed)
        shot("cards-rules-light", light = true, device = pixel7.copy(height = 1700, dpi = 280)) { page("Your rules") { com.amolven.homewren.ui.MyRulesPage(mine, none) } }
        shot("cards-mark-child-dark", device = pixel7.copy(height = 1100, dpi = 280)) {
            App(chat)
            com.amolven.homewren.ui.MarkChildDialog(people[2], people, emptyList(), "alice", none) {}
        }
        // The child's own app, in quiet hours: the row, the bar instead of the message box, and asking for someone new.
        chat.store.setChildren(emptyList(), emptyList(), mine)
        shot("cards-child-list-light", light = true) { App(chat) }
        shot("cards-quiet-dark") { App(chat, "c_family") }
        shot("cards-ask-dark") {
            Insets {
                PeopleScreen(chat, nav(), null, lookup = { com.amolven.homewren.ui.Reach("judy2@j.example", summary = "", options = emptyList(), approval = "Alice or Bob has to say yes before you can chat with them.") }, initialQuery = "judy2@j.example")
            }
        }
        chat.store.setChildren(emptyList(), emptyList(), null)

        // Accounts and their limits.
        val starts = com.amolven.homewren.core.api.NewAccounts("verified", com.amolven.homewren.core.api.AccountLimits.friend)
        shot("cards-accounts-dark") { page("Accounts") { com.amolven.homewren.ui.PeopleReachList(people, bridgeCount = 2, children = setOf("grace"), newAccounts = starts) } }
        shot("cards-limits-light", light = true, device = pixel7.copy(height = 1300, dpi = 280)) { page("Dave") { com.amolven.homewren.ui.LimitsForm("verified", com.amolven.homewren.core.api.AccountLimits.friend.copy(calls = "home"), false, {}) { _, _ -> } } }
    }

    private val people = listOf(
        com.amolven.homewren.core.api.AdminUser(addr = "alice", displayName = "Alice", admin = true, reach = "open"),
        com.amolven.homewren.core.api.AdminUser(addr = "bob", displayName = "Bob", reach = "open"),
        com.amolven.homewren.core.api.AdminUser(addr = "grace", displayName = "Grace", reach = "open"),
        com.amolven.homewren.core.api.AdminUser(addr = "dave", displayName = "Dave", reach = "verified", limits = com.amolven.homewren.core.api.AccountLimits.friend),
    )

    /** A placeholder for a camera picture (live video can't render on the JVM). */
    @Composable
    private fun Camera(label: String, top: Color, bottom: Color) {
        Box(Modifier.fillMaxSize().background(Brush.verticalGradient(listOf(top, bottom))), contentAlignment = Alignment.Center) {
            NText("camera: $label", color = Color(0x99FFFFFF))
        }
    }

    @Composable
    private fun OneToOne(video: Boolean, controls: Boolean, lock: @Composable () -> Unit, recording: com.amolven.homewren.calls.RecordingControls = com.amolven.homewren.calls.RecordingControls()) {
        OneToOneLayout(
            name = "Charlie", status = if (video) "4:12" else "0:42", warning = null, lock = lock,
            avatar = { PersonAvatar("Charlie", null, null, size = 160.dp) },
            remoteVideo = if (video) ({ Camera("Charlie", Color(0xFF4A5D73), Color(0xFF1F2733)) }) else null,
            selfVideo = if (video) ({ Camera("You", Color(0xFF5B4B3A), Color(0xFF2A2119)) }) else null,
            controlsVisible = controls, onTap = {},
            micOn = true, camOn = video,
            audio = if (video) AudioRoute(NIcons.Speaker, "Speaker", "") else AudioRoute(NIcons.Bluetooth, "Pixel Buds Pro", ""),
            onMinimize = {}, onMic = {}, onCamera = {}, onFlip = {}, onAudio = {}, onHangUp = {}, recording = recording,
        )
    }

    private data class Person(val name: String, val muted: Boolean, val speaking: Boolean)

    @Composable
    private fun Group(lock: @Composable () -> Unit, recording: com.amolven.homewren.calls.RecordingControls = com.amolven.homewren.calls.RecordingControls()) {
        val people = listOf("Charlie", "Bob", "Dave", "You")
        val tiles = people.mapIndexed { i, n -> Person(n, muted = n == "Bob", speaking = i == 0) }
        GroupCallLayout(
            title = "Family · ${people.size}", status = "12:05", warning = null, lock = lock,
            tiles = tiles,
            tile = { p, mod ->
                TileFrame(p.name, p.muted, p.speaking, mod) {
                    if (p.name == "Dave") PersonAvatar(p.name, null, null, size = 88.dp) else Camera(p.name, Color(0xFF3B4A5C), Color(0xFF1F2733))
                }
            },
            micOn = true, camOn = true, audio = AudioRoute(NIcons.Speaker, "Speaker", ""), canEnd = true,
            onMinimize = {}, onMore = {}, onMic = {}, onCamera = {}, onFlip = {}, onAudio = {}, onHangUp = {}, recording = recording,
        )
    }

    /**
     * [behind], with a sheet over it in the window the app opens for one ([SheetOverlay]), laid out as the lock's
     * sheets are: the content, then OK.
     */
    @Composable
    private fun Sheet(behind: @Composable () -> Unit, levels: Boolean = false, compromised: Boolean = false, content: @Composable () -> Unit) {
        behind()
        // The app's own sheet frame (LockSheetFrame), as the header pill and the account pill open it.
        SheetOverlay(onDismiss = {}) { LockSheetFrame(onLevels = if (levels) ({}) else null, compromised = compromised, onDismiss = {}) { content() } }
    }

    /**
     * One bridge per person (spec §10.5, §10.1): New chat's hints, a `matrix/` and a `discord/` row, no bridge for the
     * network, the bridge asked and its error; Settings › Bridges (the list, Add bridge, the token shown once).
     */
    private fun bridges() {
        val alice = chat(home, homeMedia)
        val access = com.amolven.homewren.ui.PreviewBridges()
        for ((name, light) in listOf("" to false, "-light" to true)) {
            shot("80-newchat-hints$name", light = light) { Insets { PeopleScreen(alice, nav(), null, bridges = access) } }
            shot("81-newchat-matrix$name", light = light, waitMs = 700) { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "matrix/bob:matrix.org") } }
            shot("82-newchat-discord$name", light = light, waitMs = 700) { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "discord/80351110224678912") } }
            shot("83-newchat-bridge-none$name", light = light, waitMs = 700) { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "signal/+15551234567") } }
            shot("84-newchat-open-error$name", light = light, waitMs = 700) { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "discord/999999", autoOpen = true) } }
            shot("90-bridges-list$name", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access, onBack = {}) } }
            shot("91-bridges-add-discord$name", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access, onBack = {}, initialAdd = "discord") } }
            shot("92-bridges-token$name", light = light) { Insets { com.amolven.homewren.ui.BridgesScreen(access, onBack = {}, initialToken = com.amolven.homewren.ui.PreviewBridges.PREVIEW_TOKEN) } }
        }
        shot("80b-newchat-no-bridges") { Insets { PeopleScreen(alice, nav(), null, bridges = com.amolven.homewren.ui.PreviewBridges(emptyList())) } }
        shot("80c-newchat-typed-net") { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "disc") } }
        shot("80d-newchat-net-slash") { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "matrix/") } }
        shot("83b-newchat-bridge-pending", waitMs = 700) { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "whatsapp/+15551234567") } }
        shot("84b-newchat-asking", waitMs = 700) { Still { Insets { PeopleScreen(alice, nav(), null, bridges = access, initialQuery = "matrix/slow.bob:matrix.org", autoOpen = true) } } }
        shot("85-addmember-net-slash") { Insets { PeopleScreen(alice, nav(), "c_family", bridges = access, initialQuery = "discord/123") } }
        shot("91b-bridges-add-matrix") { Insets { com.amolven.homewren.ui.BridgesScreen(access, onBack = {}, initialAdd = "matrix") } }
        shot("91c-bridges-add-other-light", light = true) { Insets { com.amolven.homewren.ui.BridgesScreen(access, onBack = {}, initialAdd = "signal") } }
        shot("93-bridges-empty") { Insets { com.amolven.homewren.ui.BridgesScreen(com.amolven.homewren.ui.PreviewBridges(emptyList()), onBack = {}) } }
        // A portal group with Dave from Discord, and Alice's chat with her own Discord bridge (its user is *discord/alice).
        val portal = chat(home, homeMedia, data = snapshotOf(
            """{"seq":5,"conversations":[
                 {"id":"c_bakers","type":"group","title":"#bakers","host":null,"federation":"off","history":"joined","tier":"external",
                  "features":["edit","reactions","replies","files"],"bridges":[{"id":"b_discord","net":"discord","name":"Discord"}],
                  "members":[${member("alice", "Alice", 2, true)},
                    {"addr":"discord/80351110224678912","display_name":"Dave","role":"member","read_n":2,"avatar":null,"kind":"bridged","bridged":{"net":"discord","remote":"dave_bakes"}}],
                  "security":{"level":"compromised","parties":[{"kind":"bridge","name":"Discord","host":"discord.com","level":"compromised","why":"Discord can read these messages."}]},
                  "last_n":2,"created_at":"2026-12-10T10:00:00Z"},
                 {"id":"c_dcbridge","type":"direct","title":null,"host":null,"federation":"off","history":"joined","tier":"external",
                  "bridges":[{"id":"b_discord","net":"discord","name":"Discord"}],
                  "members":[${member("alice", "Alice", 1, true)},{"addr":"*discord/alice","display_name":"Discord","role":"member","read_n":1,"avatar":null,"kind":"bot"}],
                  "last_n":1,"created_at":"2026-12-10T10:00:00Z"}],
               "messages":{"c_bakers":[${msg("c_bakers", 1, "discord/80351110224678912", "16:40", "Who's bringing the rye?")},${msg("c_bakers", 2, "alice", "16:44", "Me!")}],
                 "c_dcbridge":[${msg("c_dcbridge", 1, "*discord/alice", "09:12", "Logged in to Discord as alice_home.")}]}}""",
        ))
        shot("86-portal-list") { App(portal) }
        shot("86b-portal-chat") { App(portal, "c_bakers") }
        shot("86c-portal-info") { Insets { InfoScreen(portal, nav(), "c_bakers") } }
        shot("86d-portal-add-member") { Insets { PeopleScreen(portal, nav(), "c_bakers", bridges = access) } }
    }
}
