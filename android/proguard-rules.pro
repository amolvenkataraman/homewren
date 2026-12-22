# Keep rules for the release builds of every app (R8). Each library used here ships its own rules
# (kotlinx.serialization, OkHttp, Coil, Media3, MapLibre, telephoto); this file only adds what they lack.

# Ktor's client refers to JVM-only classes that are never used on Android (SLF4J's binder, JMX for its
# debug detection). Nothing references them at run time.
-dontwarn org.slf4j.impl.StaticLoggerBinder
-dontwarn java.lang.management.ManagementFactory
-dontwarn java.lang.management.RuntimeMXBean

# Stack traces in crash reports from testers keep their line numbers (the file names are hidden).
-keepattributes SourceFile,LineNumberTable
-renamesourcefileattribute SourceFile

# WebRTC (calls): its Java side is reached from native code through JNI (observers, video sinks, the library
# loader), which R8 can't see. Without these rules R8 dropped or renamed it and with it the whole call path of the
# release build (no PeerConnection, no call.join). app's checkCallPath fails the release build if that happens again.
-keep class org.webrtc.** { *; }
-dontwarn org.webrtc.**
