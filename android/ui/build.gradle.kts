// Nilaya's design system, copied from Nilaya mobile so this app looks like its sibling. Compose Multiplatform:
// everything is in commonMain except the font, the back handler and the overlay window (androidMain).
// An iOS port adds iosArm64() and iosSimulatorArm64() and writes those for iOS.
plugins {
    alias(libs.plugins.kotlin.multiplatform)
    alias(libs.plugins.android.library)
    alias(libs.plugins.kotlin.compose)
}

kotlin {
    androidTarget()

    sourceSets {
        commonMain.dependencies {
            // Foundation only: Nilaya's components are its own, not Material's.
            api(libs.cmp.runtime)
            api(libs.cmp.ui)
            api(libs.cmp.foundation)
            api(libs.cmp.animation)
        }
        androidMain.dependencies {
            api(project.dependencies.platform(libs.compose.bom))
            api(libs.activity.compose) // back handling inside a section (TabBackHandler)
        }
    }
}

android {
    namespace = "com.amolven.nilaya.ui"
}
