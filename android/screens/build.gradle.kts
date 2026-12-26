// The chat screens that don't need the phone: sign-in, the conversation list, search, new chat and add member,
// conversation info, message rendering and the message actions sheet. Compose Multiplatform on core and ui; the
// app hands them a ChatHost. What needs a JVM but not Android is in src/jvmCommonMain: the session
// (ChatBase), the chat screen, the composer and the settings. An iOS port adds iosArm64() and iosSimulatorArm64() and
// writes the actuals (use24Hour, firstGrapheme) for iOS.
plugins {
    alias(libs.plugins.kotlin.multiplatform)
    alias(libs.plugins.android.library)
    alias(libs.plugins.kotlin.compose)
}

kotlin {
    androidTarget()

    sourceSets {
        val jvmCommonMain by creating { dependsOn(commonMain.get()) }
        androidMain.get().dependsOn(jvmCommonMain)
        val jvmCommonTest by creating { dependsOn(commonTest.get()) }
        getByName("androidUnitTest").dependsOn(jvmCommonTest)
        commonMain.dependencies {
            api(project(":core"))
            api(project(":ui"))
            api(libs.coil.compose) // Coil 3 is multiplatform: the image loader itself is set up by the app
        }
        commonTest.dependencies {
            implementation(kotlin("test"))
            implementation(libs.coroutines.test)
        }
    }
}

android {
    namespace = "com.amolven.homewren.screens"
}
