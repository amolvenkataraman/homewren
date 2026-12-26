pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "homewren-android"

// Kotlin Multiplatform (Android for now; see README.md for an iOS port):
// core:    the HFCP client: API, models, sync and the store, call rules, wording and formatting (common Kotlin)
// ui:      Nilaya's design system, copied from Nilaya mobile so this app looks like its sibling (Compose Multiplatform)
// screens: the chat screens that need nothing from the phone (Compose Multiplatform, on a ChatHost)
// Android only:
// app:     the Android app (the Keystore, calls, notifications, background connection, the phone's pickers)
include(":core", ":ui", ":screens", ":app")
