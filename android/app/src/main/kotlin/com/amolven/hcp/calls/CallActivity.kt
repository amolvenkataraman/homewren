package com.amolven.hcp.calls

import android.app.PictureInPictureParams
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.os.Build
import android.os.Bundle
import android.util.Rational
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.compose.runtime.mutableStateOf
import androidx.lifecycle.lifecycleScope
import kotlinx.coroutines.launch
import com.amolven.hcp.session.Chat
import com.amolven.hcp.ui.showCall

/**
 * The incoming-call screen (over the lock screen, turning the screen on) and the call itself. Opened by the
 * incoming-call notification's full-screen intent and Answer action, by starting or joining a call in a chat, and by
 * the call bar. Finishes when the call is over; the call goes on without it (the call service holds it).
 */
class CallActivity : ComponentActivity() {
    /** Answer was tapped on the notification: answer once the permissions are sorted (true: with video). */
    private val answer = mutableStateOf<Boolean?>(null)
    private val inPip = mutableStateOf(false)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        showOverLockScreen()
        handle(intent)
        showCall { CallScreen(Chat.get(this), this, answer, inPip.value) }
        // Android 12+: go to picture-in-picture by itself when leaving a video call (gesture navigation included).
        if (Build.VERSION.SDK_INT >= 31) {
            val m = Chat.get(this).callManager
            lifecycleScope.launch {
                m.roomVersion.collect {
                    runCatching {
                        setPictureInPictureParams(
                            PictureInPictureParams.Builder().setAspectRatio(Rational(3, 4)).setAutoEnterEnabled(m.state.value.active && hasVideo()).build(),
                        )
                    }
                }
            }
        }
    }

    private fun hasVideo(): Boolean =
        Chat.get(this).callManager.anyVideo()

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    private fun handle(intent: Intent?) {
        if (intent?.action == ANSWER) answer.value = intent.getBooleanExtra(EXTRA_VIDEO, false)
    }

    @Suppress("DEPRECATION")
    private fun showOverLockScreen() {
        if (Build.VERSION.SDK_INT >= 27) {
            setShowWhenLocked(true)
            setTurnScreenOn(true)
        } else {
            window.addFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON)
        }
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
    }

    /** Leaving the screen during a video call keeps it in a small window. */
    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        enterPipIfVideo()
    }

    fun enterPipIfVideo(): Boolean {
        val m = Chat.get(this).callManager
        val s = m.state.value
        if (!s.active || !hasVideo() || !packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)) return false
        return runCatching { enterPictureInPictureMode(PictureInPictureParams.Builder().setAspectRatio(Rational(3, 4)).build()) }.getOrDefault(false)
    }

    override fun onPictureInPictureModeChanged(isInPictureInPictureMode: Boolean, newConfig: Configuration) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig)
        inPip.value = isInPictureInPictureMode
    }

    companion object {
        const val ANSWER = "com.amolven.hcp.ANSWER_CALL"
        private const val EXTRA_VIDEO = "video"

        fun intent(context: Context, action: String? = null, video: Boolean = false): Intent =
            Intent(context, CallActivity::class.java).apply {
                if (action != null) setAction(action)
                putExtra(EXTRA_VIDEO, video)
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            }
    }
}
