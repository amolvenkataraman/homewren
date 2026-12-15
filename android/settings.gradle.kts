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

rootProject.name = "hcp-android"

// Kotlin Multiplatform (only the Android target is declared today; see README.md for an iOS port):
// core:    the HCP client: API, models, sync and the store, call rules, wording and formatting (common Kotlin)
// ui:      Nilaya's design system, copied from Nilaya mobile so this app looks like its sibling (Compose Multiplatform)
// screens: the chat screens that need nothing from the phone (Compose Multiplatform, on a ChatHost)
// Android only:
// app:     the Android app (the session, the chat screen and composer, calls, notifications, background connection)
include(":core", ":ui", ":screens", ":app")
