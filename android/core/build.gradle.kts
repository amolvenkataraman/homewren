// The HCP client, shared: models, the API client, sync and the store, the call state rules, call-log wording and
// formatting. Kotlin Multiplatform with only the Android target declared today. An iOS port adds
// `iosArm64()` and `iosSimulatorArm64()` below and writes the few `actual`s under src/androidMain for iOS
// (see android/README.md, "Kotlin Multiplatform and an iOS port").
plugins {
    alias(libs.plugins.kotlin.multiplatform)
    alias(libs.plugins.android.library)
    alias(libs.plugins.kotlin.serialization)
}

kotlin {
    androidTarget()

    sourceSets {
        all {
            languageSettings.optIn("kotlin.uuid.ExperimentalUuidApi")
        }
        commonMain.dependencies {
            // Ktor's client without an engine: the platform brings one (OkHttp on Android, Darwin on iOS later);
            // tests use the mock engine. Ktor's WebSockets plugin is part of ktor-client-core.
            api(libs.ktor.client.core)
            api(libs.serialization.json)
            api(libs.kotlinx.datetime)
        }
        commonTest.dependencies {
            implementation(kotlin("test"))
            implementation(libs.ktor.client.mock)
            implementation(libs.coroutines.test)
        }
        androidUnitTest.dependencies {
            implementation(libs.ktor.client.okhttp) // the live check against a running hcpd (HCP_TEST_SERVER)
        }
    }
}

// Spec §5.4: the built-in list of third-party hosts the app refuses, copied from the spec at build time so it can't
// drift from it. It ships as a resource (hcp/third-party-hosts.json, read by builtInThirdPartyJson()); the repository's
// tools/check-third-party.py knows that file and ignores the list's own entries inside it.
val thirdPartyList = rootProject.projectDir.resolve("../spec/third-party-hosts.json")
val copyThirdPartyList by tasks.registering(Copy::class) {
    from(thirdPartyList)
    into(layout.buildDirectory.dir("generated/thirdParty/resources/hcp"))
}

android {
    namespace = "com.amolven.hcp.core"
    sourceSets["main"].resources.srcDir(layout.buildDirectory.dir("generated/thirdParty/resources").get().asFile)
    testOptions.unitTests.all {
        // The live check reads this; pass it through and rerun when it changes.
        it.inputs.property("HCP_TEST_SERVER", System.getenv("HCP_TEST_SERVER") ?: "")
    }
}

tasks.named("preBuild") { dependsOn(copyThirdPartyList) }
