import com.android.build.api.dsl.ApplicationExtension
import com.android.build.api.dsl.CommonExtension
import org.jetbrains.kotlin.gradle.dsl.KotlinAndroidProjectExtension
import org.jetbrains.kotlin.gradle.dsl.KotlinJvmProjectExtension
import org.jetbrains.kotlin.gradle.dsl.KotlinMultiplatformExtension

plugins {
    alias(libs.plugins.android.application) apply false
    alias(libs.plugins.android.library) apply false
    alias(libs.plugins.kotlin.android) apply false
    alias(libs.plugins.kotlin.jvm) apply false
    alias(libs.plugins.kotlin.multiplatform) apply false
    alias(libs.plugins.kotlin.compose) apply false
    alias(libs.plugins.compose.multiplatform) apply false
    alias(libs.plugins.kotlin.serialization) apply false
}

// What every module shares, as in Nilaya mobile: SDK levels and the Java version are one edit here.
subprojects {
    plugins.withId("org.jetbrains.kotlin.jvm") { extensions.configure<KotlinJvmProjectExtension> { jvmToolchain(17) } }
    plugins.withId("org.jetbrains.kotlin.android") { extensions.configure<KotlinAndroidProjectExtension> { jvmToolchain(17) } }
    plugins.withId("org.jetbrains.kotlin.multiplatform") { extensions.configure<KotlinMultiplatformExtension> { jvmToolchain(17) } }

    listOf("com.android.application", "com.android.library").forEach { id ->
        plugins.withId(id) {
            (extensions.getByName("android") as CommonExtension<*, *, *, *, *, *>).apply {
                compileSdk = 36
                // Android 10: TLS 1.3 on every connection. The TLS exporter the TLS-binding check reads
                // (SSLSockets.exportKeyingMaterial, spec §5.4) is Android 12 (31); before, the check stays
                // unchecked. Also java.time and the Keystore AES key (26, 23).
                defaultConfig.minSdk = 29
                compileOptions {
                    sourceCompatibility = JavaVersion.VERSION_17
                    targetCompatibility = JavaVersion.VERSION_17
                }
            }
        }
    }

    plugins.withId("org.jetbrains.kotlin.plugin.compose") {
        (extensions.getByName("android") as CommonExtension<*, *, *, *, *, *>).buildFeatures.compose = true
    }

    plugins.withId("com.android.application") {
        extensions.configure<ApplicationExtension> {
            // No dependency list encrypted with Google's key in the APK signing block, no VCS info: F-Droid-style
            // reproducible builds, as Nilaya's apps.
            dependenciesInfo {
                includeInApk = false
                includeInBundle = false
            }
            buildTypes.getByName("release") {
                vcsInfo.include = false
                isMinifyEnabled = true
                isShrinkResources = true
                proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), rootProject.file("proguard-rules.pro"))
            }
        }
    }
}
