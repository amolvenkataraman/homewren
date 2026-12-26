package com.amolven.homewren.calls

import android.content.Context
import android.graphics.SurfaceTexture
import android.view.TextureView
import org.webrtc.EglBase
import org.webrtc.EglRenderer
import org.webrtc.GlRectDrawer
import org.webrtc.VideoFrame
import org.webrtc.VideoSink
import java.util.concurrent.CountDownLatch

/**
 * A WebRTC video track drawn into a TextureView, so it can sit under other Compose content and have rounded corners
 * (a SurfaceView can't). Frames fill the view, cropped to its shape (aspect fill), and may be mirrored (our own front
 * camera). WebRTC's EglRenderer does the drawing on its own thread.
 */
class VideoTextureView(context: Context) : TextureView(context), VideoSink, TextureView.SurfaceTextureListener {
    private val renderer = EglRenderer("homewren-video")
    private var released = false

    fun init(egl: EglBase.Context) {
        renderer.init(egl, EglBase.CONFIG_PLAIN, GlRectDrawer())
        surfaceTextureListener = this
        if (isAvailable) surfaceTexture?.let { onSurfaceTextureAvailable(it, width, height) }
    }

    fun setMirror(mirror: Boolean) = renderer.setMirror(mirror)

    fun release() {
        if (released) return
        released = true
        renderer.release()
    }

    override fun onFrame(frame: VideoFrame) {
        if (!released) renderer.onFrame(frame)
    }

    override fun onSurfaceTextureAvailable(surface: SurfaceTexture, w: Int, h: Int) {
        if (released) return
        renderer.createEglSurface(surface)
        aspect(w, h)
    }

    override fun onSurfaceTextureSizeChanged(surface: SurfaceTexture, w: Int, h: Int) = aspect(w, h)

    override fun onSurfaceTextureDestroyed(surface: SurfaceTexture): Boolean {
        if (released) return true
        val done = CountDownLatch(1)
        renderer.releaseEglSurface(done::countDown)
        runCatching { done.await() }
        return true
    }

    override fun onSurfaceTextureUpdated(surface: SurfaceTexture) {}

    /** Crop frames to the view's shape: fills it like a photo, never letterboxed. */
    private fun aspect(w: Int, h: Int) {
        if (w > 0 && h > 0) renderer.setLayoutAspectRatio(w.toFloat() / h)
    }
}
