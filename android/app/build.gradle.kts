import java.util.zip.ZipFile

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.kotlin.serialization)
}

// Release signing, optional: the keystore and its passwords come from ~/.gradle/gradle.properties (or -P) or the
// environment, never from the repository. Without all four the release APK is built unsigned, as before, for
// apksigner by hand. The project never makes a key: the owner decides that (keep it offline, in two places).
fun releaseSetting(name: String): String? =
    (findProperty(name) as String?)?.takeIf { it.isNotBlank() } ?: System.getenv(name)?.takeIf { it.isNotBlank() }

val releaseSigning = listOf("HOMEWREN_RELEASE_STORE_FILE", "HOMEWREN_RELEASE_STORE_PASSWORD", "HOMEWREN_RELEASE_KEY_ALIAS", "HOMEWREN_RELEASE_KEY_PASSWORD")
    .associateWith(::releaseSetting)

// versionCode must rise with every release a phone installs over the last: HOMEWREN_VERSION_CODE (a property or the
// environment) wins; otherwise the number of commits on HEAD; 1 outside a git checkout.
val homewrenVersionCode: Int = releaseSetting("HOMEWREN_VERSION_CODE")?.toInt()
    ?: runCatching {
        providers.exec { commandLine("git", "rev-list", "--count", "HEAD"); isIgnoreExitValue = true }
            .standardOutput.asText.get().trim().toInt()
    }.getOrDefault(1)

android {
    namespace = "com.amolven.homewren"

    defaultConfig {
        // People see the app as "Chat" (strings.xml); the app ID has the project's name and never changes.
        applicationId = "com.amolven.homewren"
        targetSdk = 34
        versionCode = homewrenVersionCode
        versionName = "0.1.0"
        // Phones only: WebRTC's native library is large. -Phomewren.abi=x86_64 builds for an emulator instead (see
        // TESTING_ON_PHONE.md); never ship that one.
        ndk { abiFilters += (findProperty("homewren.abi") as String?)?.split(",") ?: listOf("arm64-v8a", "armeabi-v7a") }
    }

    if (releaseSigning.values.all { it != null }) {
        val release = signingConfigs.create("release") {
            storeFile = file(releaseSigning.getValue("HOMEWREN_RELEASE_STORE_FILE")!!)
            storePassword = releaseSigning["HOMEWREN_RELEASE_STORE_PASSWORD"]
            keyAlias = releaseSigning["HOMEWREN_RELEASE_KEY_ALIAS"]
            keyPassword = releaseSigning["HOMEWREN_RELEASE_KEY_PASSWORD"]
        }
        buildTypes.getByName("release").signingConfig = release
    }

    testOptions.unitTests.isReturnDefaultValues = true // android.util.Log in IceGuard
    // Screens rendered on the computer (Robolectric's native graphics): app/src/test/.../shots/ScreenshotsTest.kt.
    testOptions.unitTests.isIncludeAndroidResources = true
    testOptions.unitTests.all { test ->
        val shots = System.getenv("HOMEWREN_SHOTS_DIR")
        if (shots != null) test.systemProperty("homewren.shots.dir", shots) else test.exclude("**/shots/**")
        test.inputs.property("homewrenShotsDir", System.getenv("HOMEWREN_SHOTS_DIR") ?: "")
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

// R8 once stripped the whole call path from the release build (WebRTC is reached through JNI, which R8 can't see),
// and nothing noticed: the debug build and every test still had it. This fails the release build when the APK's dex
// lacks WebRTC's PeerConnection or the call signalling the app sends.
val checkCallPath by tasks.registering {
    description = "Fails if the release APK lacks the call path (org.webrtc.PeerConnection and the call.join op)."
    val apks = layout.buildDirectory.dir("outputs/apk/release")
    inputs.dir(apks)
    doLast {
        val needles = listOf("Lorg/webrtc/PeerConnection;", "call.join", "createPeerConnection")
        val files = apks.get().asFile.listFiles { f -> f.name.endsWith(".apk") }.orEmpty()
        if (files.isEmpty()) throw GradleException("checkCallPath: no release APK in ${apks.get().asFile}")
        for (apk in files) {
            val found = HashSet<String>()
            ZipFile(apk).use { zip ->
                for (e in zip.entries().asSequence().filter { it.name.matches(Regex("classes\\d*\\.dex")) }) {
                    val text = String(zip.getInputStream(e).use { it.readBytes() }, Charsets.ISO_8859_1)
                    needles.filterTo(found) { it in text }
                }
            }
            val missing = needles - found
            if (missing.isNotEmpty()) {
                throw GradleException("checkCallPath: ${apk.name} has no ${missing.joinToString(", ")}: R8 stripped calls (see proguard-rules.pro)")
            }
            logger.lifecycle("checkCallPath: ${apk.name} has the call path (${needles.joinToString(", ")})")
        }
    }
}

// R8's mapping for each release, kept by versionCode, so a crash log's obfuscated trace can be read later
// (retrace build/mappings/<versionCode>.txt crash.txt). build/ is not kept by git: copy them somewhere safe.
val archiveMapping by tasks.registering(Copy::class) {
    description = "Copies the release build's R8 mapping to build/mappings/<versionCode>.txt."
    from(layout.buildDirectory.file("outputs/mapping/release/mapping.txt"))
    into(layout.buildDirectory.dir("mappings"))
    rename { "$homewrenVersionCode.txt" }
}

tasks.matching { it.name == "assembleRelease" }.configureEach {
    finalizedBy(checkNoThirdParty, checkCallPath, archiveMapping)
    doLast {
        if (releaseSigning.values.any { it == null }) {
            logger.lifecycle(
                "Release APK is UNSIGNED (app-release-unsigned.apk): set HOMEWREN_RELEASE_STORE_FILE, HOMEWREN_RELEASE_STORE_PASSWORD, " +
                    "HOMEWREN_RELEASE_KEY_ALIAS and HOMEWREN_RELEASE_KEY_PASSWORD in ~/.gradle/gradle.properties or the environment to " +
                    "sign it, or sign it with apksigner. versionCode $homewrenVersionCode.",
            )
        } else {
            logger.lifecycle("Release APK signed with ${releaseSigning["HOMEWREN_RELEASE_KEY_ALIAS"]} from ${releaseSigning["HOMEWREN_RELEASE_STORE_FILE"]}. versionCode $homewrenVersionCode.")
        }
    }
}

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
    implementation(libs.webrtc.android) // calls: PeerConnection to the server's own media server (no STUN, no TURN)

    testImplementation(kotlin("test"))
    testImplementation(libs.junit)
    testImplementation(libs.okhttp.mockwebserver)
    testImplementation("org.robolectric:robolectric:4.14.1") // renders screens on the computer (no emulator)
}
