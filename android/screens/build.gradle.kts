// The chat screens that don't need the phone: sign-in, the conversation list, search, new chat and add member,
// conversation info, message rendering and the message actions sheet. Compose Multiplatform on core and ui; the
// app hands them a ChatHost. Android-only screens (the chat screen with its composer and attachments, account
// settings, calls) stay in :app. Only the Android target is declared today; an iOS port adds iosArm64() and
// iosSimulatorArm64() and writes the two actuals in src/androidMain (use24Hour, firstGrapheme) for iOS.
plugins {
    alias(libs.plugins.kotlin.multiplatform)
    alias(libs.plugins.android.library)
    alias(libs.plugins.kotlin.compose)
}

kotlin {
    androidTarget()

    sourceSets {
        commonMain.dependencies {
            api(project(":core"))
            api(project(":ui"))
            api(libs.coil.compose) // Coil 3 is multiplatform: the image loader itself is set up by the app
        }
    }
}

android {
    namespace = "com.amolven.hcp.screens"
}
