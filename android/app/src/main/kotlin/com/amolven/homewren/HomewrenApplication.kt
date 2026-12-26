package com.amolven.homewren

import android.app.Application
import coil3.ImageLoader
import coil3.SingletonImageLoader
import coil3.disk.DiskCache
import coil3.network.okhttp.OkHttpNetworkFetcherFactory
import com.amolven.homewren.session.Chat
import com.amolven.homewren.session.Reach
import okio.Path.Companion.toOkioPath

class HomewrenApplication : Application() {
    override fun onCreate() {
        super.onCreate()
        // Our own crash log, on the phone only (Account › Send crash log to…); no crash-reporting service.
        CrashLog.install(this)
        // Images (avatars, thumbnails, photos) share the API's OkHttp client. Signed URLs change every time they are
        // served, so requests key their caches by file id and variant (see ui/Images.kt), not by URL.
        SingletonImageLoader.setSafe { context ->
            ImageLoader.Builder(context)
                .components { add(OkHttpNetworkFetcherFactory(callFactory = { Reach.files })) }
                .diskCache {
                    DiskCache.Builder().directory(context.cacheDir.resolve("images").toOkioPath())
                        .maxSizePercent(0.02).minimumMaxSizeBytes(64L shl 20).maximumMaxSizeBytes(512L shl 20)
                        .build()
                }
                .build()
        }
        Chat.get(this) // restores the session and the cache, so the first screen has them
    }
}
