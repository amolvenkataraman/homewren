package com.amolven.homewren.core

import kotlinx.coroutines.CoroutineDispatcher

/**
 * What core needs from the platform. Everything else in core is common Kotlin. An iOS port writes these `actual`s
 * (and [com.amolven.homewren.core.text.systemDateNames]) in src/iosMain:
 * - [ioDispatcher]: `Dispatchers.IO` (kotlinx.coroutines has it on iOS too).
 * - `systemDateNames()`: weekday, month and AM/PM names and the short time style from NSDateFormatter.
 * - [Lock]: a lock (NSRecursiveLock, or atomicfu's SynchronizedObject).
 * - [builtInThirdPartyJson]: the spec's third-party list, bundled with the app (copy spec/third-party-hosts.json into
 *   the iOS bundle the way core/build.gradle.kts copies it into the Android resources).
 */
internal expect val ioDispatcher: CoroutineDispatcher

/** A mutual-exclusion lock for the few maps touched from several threads (on Android, a ReentrantLock). */
internal expect class Lock() {
    fun <T> withLock(block: () -> T): T
}

/** What people call the thing this app runs on, for "This phone was signed out…": "phone" or "computer". */
expect val thisDevice: String

/** What this app says it is when it signs in and about presence (spec §6.12): `mobile` or `desktop`. */
val devicePlatform: String get() = if (thisDevice == "phone") "mobile" else "desktop"

/** The text of spec/third-party-hosts.json as it was at build time (spec §5.4). */
internal expect fun builtInThirdPartyJson(): String
