plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.kotlin.serialization)
}

android {
    namespace = "com.amolven.hcp"

    defaultConfig {
        // "Chat" is a working name; the app ID stays when it is renamed.
        applicationId = "com.amolven.hcp"
        targetSdk = 34
        versionCode = 1
        versionName = "0.1.0"
        // Phones only: WebRTC's native library is large, and nobody runs this on an x86 emulator.
        ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a") }
    }

    testOptions.unitTests.isReturnDefaultValues = true // android.util.Log in IceGuard
    // Screens rendered on the computer (Robolectric's native graphics): app/src/test/.../shots/ScreenshotsTest.kt.
    testOptions.unitTests.isIncludeAndroidResources = true
    testOptions.unitTests.all { test ->
        val shots = System.getenv("HCP_SHOTS_DIR")
        if (shots != null) test.systemProperty("hcp.shots.dir", shots) else test.exclude("**/shots/**")
        test.inputs.property("hcpShotsDir", System.getenv("HCP_SHOTS_DIR") ?: "")
    }

    lint {
        // The app is sideloaded and never goes through Google Play: Play-only checks don't apply.
        disable += setOf("ExpiredTargetSdkVersion", "OldTargetApi", "GradleDependency", "NewerVersionAvailable", "AndroidGradlePluginVersion")
        abortOnError = true
    }
}

// The release APK must not name a third-party host (public STUN/TURN, vendor push, analytics, crash reporting, CDNs,
// hosted fonts): the repository's shared checker runs after every release build and fails it on a finding.
val checkNoThirdParty by tasks.registering(Exec::class) {
    description = "Scans the release APK for third-party hosts (../tools/check-third-party.py)."
    val apks = layout.buildDirectory.dir("outputs/apk/release")
    inputs.dir(apks)
    commandLine("python3", "-I", rootProject.projectDir.resolve("../tools/check-third-party.py").path, apks.get().asFile.path)
}
tasks.matching { it.name == "assembleRelease" }.configureEach { finalizedBy(checkNoThirdParty) }

dependencies {
    implementation(project(":core"))
    implementation(project(":ui"))
    implementation(project(":screens"))
    implementation(libs.activity.compose)
    implementation(libs.androidx.core) // NotificationCompat (MessagingStyle, inline reply), ServiceCompat
    implementation(libs.okhttp)
    implementation(libs.ktor.client.okhttp)
    implementation(libs.coil.compose)
    implementation(libs.coil.network.okhttp)
    implementation(libs.telephoto.coil3)
    implementation(libs.webrtc.android) // calls: PeerConnection to hcpd's own media server (no STUN, no TURN)

    testImplementation(kotlin("test"))
    testImplementation(libs.junit)
    testImplementation("org.robolectric:robolectric:4.14.1") // renders screens on the computer (no emulator)
}
