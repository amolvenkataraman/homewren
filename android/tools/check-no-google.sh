#!/usr/bin/env bash
# Fails if any app would ship a Google service or a tracker, or the sources reach for one, or the release APK
# names a third-party host (the repository's shared ../tools/check-third-party.py: public STUN/TURN, vendor push,
# analytics, CDNs; the release build runs the same check after assembling).
# The apps must work on a phone with no Google services at all, and F-Droid must accept them:
# no Play Services, Firebase, Play Core / in-app updates, ML Kit, Crashlytics, Google Fonts
# downloads, analytics or crash reporting. Copied from Nilaya mobile; run from android/:
#
#     tools/check-no-google.sh
#
# This runs Gradle once, so it is as heavy as a build: run it niced on a busy machine.
# Plain open-source libraries that only live under com.google (Guava, Gson, Accompanist) are fine.
set -euo pipefail
cd "$(dirname "$0")/.."

# Group prefixes of Google services and trackers in a resolved dependency tree.
forbidden='com\.google\.android\.gms|com\.google\.firebase|com\.google\.android\.play|com\.android\.vending|'\
'com\.google\.mlkit|com\.google\.android\.libraries\.(places|maps|identity)|com\.crashlytics|io\.fabric|'\
'com\.google\.android\.datatransport|com\.google\.android\.ump|com\.google\.ads|com\.google\.android\.recaptcha|'\
'io\.sentry|com\.bugsnag|com\.instabug|com\.microsoft\.appcenter|com\.amplitude|com\.mixpanel|com\.segment|'\
'com\.onesignal|com\.adjust|com\.appsflyer|com\.facebook\.(android|core)'

# Things in the sources that would reach Google at run time or pull a Google service in at build time.
forbidden_source='fonts\.googleapis|fonts\.gstatic|GoogleFont|googleapis\.com|google-services|com\.google\.gms|'\
'firebase|crashlytics|play-services|playIntegrity|SafetyNet'

status=0
for name in :app; do
    tree=$(./gradlew -q "$name:dependencies" --configuration releaseRuntimeClasspath)
    if hits=$(grep -E "$forbidden" <<<"$tree"); then
        echo "FAIL $name pulls in a Google service or tracker:"
        echo "$hits"
        status=1
    else
        echo "ok   $name dependencies"
    fi
done

if hits=$(grep -rnIiE "$forbidden_source" --include='*.kt' --include='*.kts' --include='*.xml' --include='*.toml' \
        --include='*.properties' --include='*.pro' --exclude-dir=build --exclude-dir=.gradle . ); then
    echo "FAIL the sources mention a Google service:"
    echo "$hits"
    status=1
else
    echo "ok   sources"
fi
release=app/build/outputs/apk/release
if [ -d "$release" ]; then
    if python3 -I ../tools/check-third-party.py "$release"; then
        echo "ok   release APK"
    else
        echo "FAIL the release APK names a third-party host (above)"
        status=1
    fi
else
    echo "skip release APK not built yet (./gradlew :app:assembleRelease runs the same check)"
fi
exit $status
