// The HFCP client, shared: models, the API client, sync and the store, the call state rules, call-log wording and
// formatting. Kotlin Multiplatform for Android. What needs a JVM but not Android (OkHttp,
// TLS checks, reaching the server, the cache's files) is in src/jvmCommonMain. An iOS port adds `iosArm64()` and
// `iosSimulatorArm64()` below and writes the `actual`s for iOS (see android/README.md, "Kotlin Multiplatform and an
// iOS port").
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
        val jvmCommonMain by creating {
            dependsOn(commonMain.get())
            dependencies {
                api(libs.ktor.client.okhttp)
                api(libs.okhttp)
            }
        }
        androidMain.get().dependsOn(jvmCommonMain)
        val jvmCommonTest by creating {
            dependsOn(commonTest.get())
            dependencies { implementation(libs.okhttp.mockwebserver) } // a WebSocket server for the sync engine's tests
        }
        getByName("androidUnitTest").dependsOn(jvmCommonTest)
        commonTest.dependencies {
            implementation(kotlin("test"))
            implementation(libs.ktor.client.mock)
            implementation(libs.coroutines.test)
        }
    }
}

// Spec §5.4: the built-in list of third-party hosts the app refuses, copied from the spec at build time so it can't
// drift from it. It ships as a resource (hfcp/third-party-hosts.json, read by builtInThirdPartyJson()); the repository's
// tools/check-third-party.py knows that file and ignores the list's own entries inside it.
val thirdPartyList = rootProject.projectDir.resolve("../spec/third-party-hosts.json")
val copyThirdPartyList by tasks.registering(Copy::class) {
    from(thirdPartyList)
    into(layout.buildDirectory.dir("generated/thirdParty/resources/hfcp"))
}

android {
    namespace = "com.amolven.homewren.core"
    sourceSets["main"].resources.srcDir(layout.buildDirectory.dir("generated/thirdParty/resources").get().asFile)
    // The Android plugin doesn't look in the shared JVM source set for the unit tests' files.
    sourceSets["test"].resources.srcDir("src/jvmCommonTest/resources")
    testOptions.unitTests.all {
        // The live check reads this; pass it through and rerun when it changes.
        it.inputs.property("HOMEWREN_TEST_SERVER", System.getenv("HOMEWREN_TEST_SERVER") ?: "")
    }
}

tasks.named("preBuild") { dependsOn(copyThirdPartyList) }
