package com.amolven.homewren

import android.content.Intent
import android.os.Bundle
import android.view.MotionEvent
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import com.amolven.homewren.delivery.Delivery
import com.amolven.homewren.session.Chat
import com.amolven.homewren.ui.HomewrenApp
import com.amolven.homewren.ui.LocalDiscordLayout
import com.amolven.homewren.ui.showApp

class MainActivity : ComponentActivity() {
    /** A conversation to open, from a notification. */
    private val openConv = mutableStateOf<String?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (savedInstanceState == null) {
            openConv.value = intent?.getStringExtra(EXTRA_CONV)
            pairing(intent)
        }
        val chat = Chat.get(this)
        showApp {
            CompositionLocalProvider(LocalDiscordLayout provides chat.settings.discordLayoutState.value) {
                HomewrenApp(chat, openConv)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        intent.getStringExtra(EXTRA_CONV)?.let { openConv.value = it }
        pairing(intent)
    }

    private fun pairing(intent: Intent?) {
        if (intent?.action == Intent.ACTION_VIEW) intent.dataString?.let { Chat.get(this).offerPairing(it) }
    }

    override fun onStart() {
        super.onStart()
        val chat = Chat.get(this)
        chat.foreground = true
        chat.noteInput()
        chat.hold(HOLD)
        chat.refreshAccount()
        // The app on screen may start the foreground service (Android 12+ allows it only from the foreground,
        // at boot and after an update).
        Delivery.update(this)
    }

    override fun onStop() {
        val chat = Chat.get(this)
        chat.foreground = false
        chat.updateActivity()
        chat.setOnScreen(null)
        chat.release(HOLD)
        super.onStop()
    }

    /** Every touch: the phone is in use (presence, §6.12). */
    override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
        if (ev.actionMasked == MotionEvent.ACTION_DOWN) Chat.get(this).noteInput()
        return super.dispatchTouchEvent(ev)
    }

    companion object {
        const val EXTRA_CONV = "conv"
        private const val HOLD = "ui"
    }
}
