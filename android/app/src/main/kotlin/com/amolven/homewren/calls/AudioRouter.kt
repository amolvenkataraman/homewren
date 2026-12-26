package com.amolven.homewren.calls

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioDeviceCallback
import android.media.AudioDeviceInfo
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread

/** Where call audio plays (the picker's rows). */
sealed class AudioDevice {
    data object Earpiece : AudioDevice()
    data object Speakerphone : AudioDevice()
    data object WiredHeadset : AudioDevice()
    data class BluetoothHeadset(val name: String) : AudioDevice()
}

/**
 * Call audio routing with the platform's own AudioManager (no extra library): communication mode and audio focus for
 * the call, the outputs there are (earpiece, speaker, a wired or Bluetooth headset), and the one in use. A headset
 * that is plugged in or connects during the call is chosen at once; one that goes away falls back to the preferred
 * order. On Android 12+ the route is `setCommunicationDevice`; before that, the speakerphone flag and Bluetooth SCO.
 *
 * Android's sound service can take seconds to answer (a Bluetooth headset connecting, a busy phone), so it is only ever
 * asked on a thread of its own, one thing after the other; the screen reads what was last known.
 */
class AudioRouter(context: Context, private val changed: () -> Unit) {
    private val am = context.getSystemService(AudioManager::class.java)
    internal val handler by lazy { Handler(HandlerThread("homewren-call-audio").apply { start() }.looper) }
    private var focus: AudioFocusRequest? = null
    private var savedMode = AudioManager.MODE_NORMAL
    private var started = false

    /** First available wins when nothing was picked (headsets first; voice calls on the earpiece, video on the speaker). */
    private var preferred: List<Class<out AudioDevice>> = voicePreference

    /** Where the sound goes now, or null before the first answer. */
    @Volatile var selected: AudioDevice? = null
        private set

    /** The outputs there are now, in a stable order. */
    @Volatile var available: List<AudioDevice> = emptyList()
        private set
    private var picked = false

    private val callback = object : AudioDeviceCallback() {
        override fun onAudioDevicesAdded(added: Array<out AudioDeviceInfo>) {
            // A headset arriving mid-call takes over, as on a phone call.
            val headset = added.any { it.isSink && (it.type in wiredTypes || it.type in btTypes) }
            if (headset) picked = false
            refresh()
        }

        override fun onAudioDevicesRemoved(removed: Array<out AudioDeviceInfo>) {
            if (removed.any { r -> selected?.let { matches(r, it) } == true }) picked = false
            refresh()
        }
    }

    fun start(video: Boolean) = later { begin(video) }

    fun stop() = later { end() }

    /** The person picked an output. */
    fun select(d: AudioDevice) = later {
        if (!started) return@later
        picked = true
        route(d)
    }

    /** Turning the camera on in a voice call: to the speaker, unless a headset is in. */
    fun preferSpeakerOverEarpiece() = later {
        if (started && selected is AudioDevice.Earpiece) outputs().firstOrNull { it is AudioDevice.Speakerphone }?.let(::route)
    }

    private fun later(what: () -> Unit) {
        handler.post(what)
    }

    // ---------------------------------------------------------------- on the audio thread

    private fun begin(video: Boolean) {
        if (started) return
        started = true
        preferred = if (video) videoPreference else voicePreference
        savedMode = am.mode
        val attrs = AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION).setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build()
        focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT).setAudioAttributes(attrs).build().also { runCatching { am.requestAudioFocus(it) } }
        am.mode = AudioManager.MODE_IN_COMMUNICATION
        am.registerAudioDeviceCallback(callback, handler)
        picked = false
        refresh()
    }

    private fun end() {
        if (!started) return
        started = false
        am.unregisterAudioDeviceCallback(callback)
        if (Build.VERSION.SDK_INT >= 31) {
            runCatching { am.clearCommunicationDevice() }
        } else {
            @Suppress("DEPRECATION")
            run {
                am.isSpeakerphoneOn = false
                if (am.isBluetoothScoOn) {
                    am.isBluetoothScoOn = false
                    am.stopBluetoothSco()
                }
            }
        }
        am.mode = savedMode
        focus?.let { runCatching { am.abandonAudioFocusRequest(it) } }
        focus = null
        selected = null
        available = emptyList()
    }

    private fun outputs(): List<AudioDevice> {
        val outs = am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)
        val list = ArrayList<AudioDevice>()
        outs.firstOrNull { it.type in btTypes }?.let { list += AudioDevice.BluetoothHeadset(it.productName?.toString().orEmpty()) }
        if (outs.any { it.type in wiredTypes }) list += AudioDevice.WiredHeadset
        if (outs.any { it.type == AudioDeviceInfo.TYPE_BUILTIN_EARPIECE }) list += AudioDevice.Earpiece
        list += AudioDevice.Speakerphone
        available = list
        return list
    }

    private fun refresh() {
        if (!started) return
        val avail = outputs()
        val keep = selected?.takeIf { picked && avail.any { a -> a::class == it::class } }
        val next = keep ?: preferred.firstNotNullOfOrNull { cls -> avail.firstOrNull { cls.isInstance(it) } } ?: avail.firstOrNull()
        if (next != null) route(next) else changed()
    }

    private fun route(d: AudioDevice) {
        if (Build.VERSION.SDK_INT >= 31) {
            val info = am.availableCommunicationDevices.firstOrNull { matches(it, d) }
            if (info != null) runCatching { am.setCommunicationDevice(info) }
        } else {
            @Suppress("DEPRECATION")
            run {
                val bt = d is AudioDevice.BluetoothHeadset
                if (bt && !am.isBluetoothScoOn) {
                    runCatching { am.startBluetoothSco() }
                    am.isBluetoothScoOn = true
                } else if (!bt && am.isBluetoothScoOn) {
                    am.isBluetoothScoOn = false
                    runCatching { am.stopBluetoothSco() }
                }
                am.isSpeakerphoneOn = d is AudioDevice.Speakerphone
            }
        }
        selected = d
        changed()
    }

    private fun matches(info: AudioDeviceInfo, d: AudioDevice): Boolean = when (d) {
        AudioDevice.Earpiece -> info.type == AudioDeviceInfo.TYPE_BUILTIN_EARPIECE
        AudioDevice.Speakerphone -> info.type == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER
        AudioDevice.WiredHeadset -> info.type in wiredTypes
        is AudioDevice.BluetoothHeadset -> info.type in btTypes
    }

    companion object {
        private val wiredTypes = buildSet {
            add(AudioDeviceInfo.TYPE_WIRED_HEADSET)
            add(AudioDeviceInfo.TYPE_WIRED_HEADPHONES)
            add(AudioDeviceInfo.TYPE_USB_HEADSET)
        }
        private val btTypes = buildSet {
            add(AudioDeviceInfo.TYPE_BLUETOOTH_SCO)
            if (Build.VERSION.SDK_INT >= 31) add(AudioDeviceInfo.TYPE_BLE_HEADSET)
        }
        val voicePreference: List<Class<out AudioDevice>> =
            listOf(AudioDevice.BluetoothHeadset::class.java, AudioDevice.WiredHeadset::class.java, AudioDevice.Earpiece::class.java, AudioDevice.Speakerphone::class.java)
        val videoPreference: List<Class<out AudioDevice>> =
            listOf(AudioDevice.BluetoothHeadset::class.java, AudioDevice.WiredHeadset::class.java, AudioDevice.Speakerphone::class.java, AudioDevice.Earpiece::class.java)
    }
}
