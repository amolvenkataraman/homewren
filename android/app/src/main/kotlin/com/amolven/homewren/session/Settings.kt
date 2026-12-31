package com.amolven.homewren.session

import android.content.Context

/** The app's own preferences (not the account's). */
class Settings(context: Context) {
    private val prefs = context.getSharedPreferences("settings", Context.MODE_PRIVATE)

    /** Keep the connection open in the background (the foreground service), so messages arrive with the app closed. */
    var backgroundDelivery: Boolean
        get() = prefs.getBoolean(BACKGROUND, true)
        set(value) = prefs.edit().putBoolean(BACKGROUND, value).apply()

    /** Chat message layout: false = Bubbles (iMessage/Google Messages), true = Discord-style left-aligned rows. */
    var discordLayout: Boolean
        get() = prefs.getBoolean(DISCORD_LAYOUT, false)
        set(value) {
            prefs.edit().putBoolean(DISCORD_LAYOUT, value).apply()
            _discordLayoutState.value = value
        }

    private val _discordLayoutState = androidx.compose.runtime.mutableStateOf(prefs.getBoolean(DISCORD_LAYOUT, false))
    val discordLayoutState: androidx.compose.runtime.State<Boolean> get() = _discordLayoutState

    /** Whether the app has asked for the notification permission once already (Android 13+). */
    var askedNotifications: Boolean
        get() = prefs.getBoolean(ASKED_NOTIFY, false)
        set(value) = prefs.edit().putBoolean(ASKED_NOTIFY, value).apply()

    /** Android 14+: whether the app has offered the "full-screen notifications" setting (incoming calls) once. */
    var askedFullScreenIntent: Boolean
        get() = prefs.getBoolean(ASKED_FSI, false)
        set(value) = prefs.edit().putBoolean(ASKED_FSI, value).apply()

    /** A call happened while full-screen notifications were off: offer the setting at the next chance. */
    var fullScreenPromptDue: Boolean
        get() = prefs.getBoolean(FSI_DUE, false)
        set(value) = prefs.edit().putBoolean(FSI_DUE, value).apply()

    /** Servers whose third-party warning (a tunnel or cloud host in the path, spec §5.4) the person has seen. */
    fun warnedAbout(origin: String): Boolean = origin in prefs.getStringSet(WARNED, emptySet()).orEmpty()

    fun setWarnedAbout(origin: String) {
        prefs.edit().putStringSet(WARNED, prefs.getStringSet(WARNED, emptySet()).orEmpty() + origin).apply()
    }

    private companion object {
        const val WARNED = "third_party_warned"
        const val ASKED_FSI = "asked_full_screen_intent"
        const val FSI_DUE = "full_screen_prompt_due"
        const val BACKGROUND = "background_delivery"
        const val DISCORD_LAYOUT = "discord_layout"
        const val ASKED_NOTIFY = "asked_notifications"
    }
}
