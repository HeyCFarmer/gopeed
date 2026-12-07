#!/usr/bin/env bash
# Shared helpers for the local release build scripts.
#
# The scripts in this directory build the same artifacts the upstream CI
# pipeline builds, but on the local machine, without any telemetry.

set -o pipefail

# ---------------------------------------------------------------------------
# Colors and logging
# ---------------------------------------------------------------------------

if [[ -t 1 ]] && [[ "${NO_COLOR:-}" == "" ]]; then
    _C_RED='\033[0;31m'
    _C_GREEN='\033[0;32m'
    _C_YELLOW='\033[0;33m'
    _C_BLUE='\033[0;34m'
    _C_BOLD='\033[1m'
    _C_RESET='\033[0m'
else
    _C_RED='' _C_GREEN='' _C_YELLOW='' _C_BLUE='' _C_BOLD='' _C_RESET=''
fi

log()   { printf '%s==>%s %s\n' "$_C_BLUE" "$_C_RESET" "$*"; }
step()  { printf '%s  ->%s %s\n' "$_C_BLUE" "$_C_RESET" "$*"; }
ok()    { printf '%s  ok%s %s\n' "$_C_GREEN" "$_C_RESET" "$*"; }
warn()  { printf '%swarn%s %s\n' "$_C_YELLOW" "$_C_RESET" "$*" >&2; }
die()   { printf '%serror%s %s\n' "$_C_RED" "$_C_RESET" "$*" >&2; exit 1; }

# ---------------------------------------------------------------------------
# Repository layout
# ---------------------------------------------------------------------------

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
FLUTTER_DIR="$REPO_ROOT/ui/flutter"
DIST_DIR="$REPO_ROOT/dist"

# ---------------------------------------------------------------------------
# Toolchain discovery
# ---------------------------------------------------------------------------

# resolve_flutter locates the Flutter SDK. The FLUTTER environment variable
# wins, then the flutter command on PATH, then the SDK recorded in
# android/local.properties.
resolve_flutter() {
    if [[ -n "${FLUTTER:-}" ]]; then
        echo "$FLUTTER"
        return
    fi
    if command -v flutter >/dev/null 2>&1; then
        command -v flutter
        return
    fi
    local props="$FLUTTER_DIR/android/local.properties"
    if [[ -f "$props" ]]; then
        # Only the SDK path is read. The file also holds signing secrets,
        # which are never printed and never used here.
        local sdk
        sdk="$(sed -n 's/^flutter\.sdk=//p' "$props" | head -n1 | tr -d '\r')"
        if [[ -n "$sdk" && -x "$sdk/bin/flutter" ]]; then
            echo "$sdk/bin/flutter"
            return
        fi
    fi
    return 1
}

# resolve_go locates the Go toolchain.
resolve_go() {
    if [[ -n "${GO:-}" ]]; then
        echo "$GO"
        return
    fi
    if command -v go >/dev/null 2>&1; then
        command -v go
        return
    fi
    return 1
}

# resolve_android_sdk locates the Android SDK. The signing material is NOT
# read here, the Gradle build reads it from local.properties on its own.
resolve_android_sdk() {
    local candidates=()
    [[ -n "${ANDROID_HOME:-}" ]] && candidates+=("$ANDROID_HOME")
    [[ -n "${ANDROID_SDK_ROOT:-}" ]] && candidates+=("$ANDROID_SDK_ROOT")
    candidates+=("$HOME/Android/Sdk" "$HOME/Library/Android/sdk" "/usr/lib/android-sdk")
    local dir
    for dir in "${candidates[@]}"; do
        if [[ -d "$dir" ]]; then
            echo "$dir"
            return
        fi
    done
    return 1
}

# resolve_jdk17 locates a JDK 17 installation. The project targets Java 17,
# and the build has to run on a known JDK: the Kotlin Gradle plugin otherwise
# picks the highest JDK it can find, which produces an inconsistent JVM
# target when more than one JDK is installed.
resolve_jdk17() {
    local candidates=()
    [[ -n "${JDK17_HOME:-}" ]] && candidates+=("$JDK17_HOME")
    [[ -n "${JAVA_HOME:-}" ]] && candidates+=("$JAVA_HOME")

    local dir
    for dir in /usr/lib/jvm/*/ /usr/java/*/ /opt/java/*/ /opt/jdk/*/ \
               "$HOME"/.jdks/*/ "$HOME"/.sdkman/candidates/java/*/ \
               "$HOME"/Develop/tools/jdk/*/ "$HOME"/tools/jdk/*/ \
               /Library/Java/JavaVirtualMachines/*/Contents/Home/; do
        [[ -d "$dir" ]] && candidates+=("${dir%/}")
    done

    local java_bin
    java_bin="$(command -v java 2>/dev/null || true)"
    if [[ -n "$java_bin" ]]; then
        local real
        real="$(readlink -f "$java_bin" 2>/dev/null || echo "$java_bin")"
        candidates+=("$(dirname "$(dirname "$real")")")
    fi

    local candidate version
    for candidate in "${candidates[@]}"; do
        [[ -x "$candidate/bin/java" ]] || continue
        version="$("$candidate/bin/java" -version 2>&1 | head -1 | sed -nE 's/.*version "([0-9]+).*/\1/p')"
        if [[ "$version" == "17" ]]; then
            echo "$candidate"
            return 0
        fi
    done
    return 1
}

# gradle_jdk_env prints the environment assignments that pin the Gradle
# toolchain to a single JDK. The property names contain characters that bash
# cannot export, so they are passed to the command with env(1).
gradle_jdk_env() {
    local java_home="$1"
    printf 'ORG_GRADLE_PROJECT_org.gradle.java.installations.auto-detect=false\n'
    printf 'ORG_GRADLE_PROJECT_org.gradle.java.installations.paths=%s\n' "$java_home"
}

# pin_gradle_toolchain makes Gradle resolve exactly one JDK.
#
# Flutter runs Gradle with a fixed environment (only JAVA_HOME and PATH), so
# the toolchain settings cannot be passed as environment variables. They are
# appended to the project gradle.properties for the duration of the build and
# removed again afterwards.
#
# Without this, the Kotlin Gradle plugin picks the highest JDK installed on
# the machine. On a machine with several JDKs that produces an inconsistent
# JVM target, because the app module pins Java 17 while the plugin modules
# inherit the JDK that happens to be installed.
#
# It prints the path of the backup file, pass it to restore_gradle_toolchain.
pin_gradle_toolchain() {
    local java_home="$1"
    local unsigned="${2:-0}"
    local props="$FLUTTER_DIR/android/gradle.properties"
    [[ -f "$props" ]] || return 0
    local backup
    backup="$(mktemp)"
    cp "$props" "$backup"
    {
        printf '\n'
        printf '# Added by scripts/build.sh for this build only.\n'
        printf '# Flutter picks the JDK of the Android Studio installation before it\n'
        printf '# looks at JAVA_HOME, and the Kotlin Gradle plugin then resolves the\n'
        printf '# highest JDK on the machine. Pin both so the JVM target is 17.\n'
        printf 'org.gradle.java.home=%s\n' "$java_home"
        printf 'org.gradle.java.installations.auto-detect=false\n'
        printf 'org.gradle.java.installations.paths=%s\n' "$java_home"
        if [[ "$unsigned" == "1" ]]; then
            printf '# Do not sign the release build with the production key.\n'
            printf 'gopeed.unsigned=true\n'
        fi
    } >> "$props"
    echo "$backup"
}

# restore_gradle_toolchain puts the original gradle.properties back.
restore_gradle_toolchain() {
    local backup="$1"
    [[ -z "$backup" ]] && return 0
    [[ -f "$backup" ]] || return 0
    cp "$backup" "$FLUTTER_DIR/android/gradle.properties"
    rm -f "$backup"
}

# stop_gradle_daemons restarts the Gradle daemon. The toolchain registry is
# cached inside a running daemon, so a daemon that was started with different
# JDK settings keeps resolving the old ones.
stop_gradle_daemons() {
    local android_dir="$FLUTTER_DIR/android"
    [[ -x "$android_dir/gradlew" ]] || return 0
    (cd "$android_dir" && ./gradlew --stop >/dev/null 2>&1) || true
}

require_cmd() {
    local cmd="$1" hint="${2:-}"
    if ! command -v "$cmd" >/dev/null 2>&1; then
        if [[ -n "$hint" ]]; then
            die "'$cmd' not found. $hint"
        fi
        die "'$cmd' not found in PATH."
    fi
}

# check_flutter_version compares the installed Flutter SDK with the version the
# project pins. A newer Flutter can demand a newer Gradle than the checked in
# wrapper provides, and that failure only shows up minutes into the build.
check_flutter_version() {
    local flutter_bin="$1"
    local pinned current
    pinned="$(sed -nE 's/^[[:space:]]*flutter:[[:space:]]*"?[^0-9]*([0-9]+\.[0-9]+\.[0-9]+).*/\1/p' \
        "$FLUTTER_DIR/pubspec.yaml" | head -n1)"
    current="$("$flutter_bin" --version 2>/dev/null | sed -nE 's/^Flutter ([0-9]+\.[0-9]+\.[0-9]+).*/\1/p' | head -n1)"
    [[ -z "$current" ]] && return 0
    step "flutter ver  : $current (the project pins >= $pinned)"
    if [[ -n "$pinned" && "$current" != "$pinned" ]]; then
        warn "the installed Flutter ($current) is not the pinned version ($pinned). A different Flutter release can require a newer Gradle than ui/flutter/android/gradle/wrapper provides."
    fi
}

# ---------------------------------------------------------------------------
# Version handling
# ---------------------------------------------------------------------------

# read_pubspec_version prints "<name>+<build>" from ui/flutter/pubspec.yaml.
read_pubspec_version() {
    sed -nE 's/^version:[[:space:]]*([0-9]+\.[0-9]+\.[0-9]+)(\+[0-9]+)?[[:space:]]*$/\1\2/p' \
        "$FLUTTER_DIR/pubspec.yaml" | head -n1
}

# resolve_version prints the version to stamp into the binaries.
# The VERSION environment variable wins over the pubspec value.
resolve_version() {
    local version="${VERSION:-}"
    if [[ -z "$version" ]]; then
        version="$(read_pubspec_version)"
    fi
    [[ -z "$version" ]] && die "cannot determine the version, set VERSION=1.2.3"
    echo "$version"
}

# split_version prints "<name>" and "<build>" of a "<name>+<build>" string.
split_version() {
    local full="$1"
    local name="${full%%+*}"
    local build="${full##*+}"
    [[ "$build" == "$full" ]] && build=""
    printf '%s %s\n' "$name" "$build"
}

# ---------------------------------------------------------------------------
# Dart defines
# ---------------------------------------------------------------------------

# dart_defines prints the --dart-define arguments for a Flutter build.
#
# The analytics defines are deliberately opt-in. Without --with-analytics the
# built application never reports anything, and the GA4 code path is removed
# from the binary by the compiler.
dart_defines() {
    local channel="$1"
    local args=(--dart-define="UPDATE_CHANNEL=$channel")
    if [[ "${WITH_ANALYTICS:-0}" == "1" ]]; then
        [[ -z "${GA4_MEASUREMENT_ID:-}" ]] && die "--with-analytics needs GA4_MEASUREMENT_ID"
        [[ -z "${GA4_API_SECRET:-}" ]] && die "--with-analytics needs GA4_API_SECRET"
        args+=(--dart-define="GA4_ENABLED=true")
        args+=(--dart-define="GA4_MEASUREMENT_ID=$GA4_MEASUREMENT_ID")
        args+=(--dart-define="GA4_API_SECRET=$GA4_API_SECRET")
    fi
    printf '%s\n' "${args[@]}"
}

# ---------------------------------------------------------------------------
# Go core
# ---------------------------------------------------------------------------

GO_LDFLAGS_BASE="-w -s"

# go_ldflags prints the linker flags for a Go binary, stamping the version.
go_ldflags() {
    local version="$1"
    echo "$GO_LDFLAGS_BASE -X github.com/GopeedLab/gopeed/pkg/base.Version=$version"
}

# build_go_exec builds one of the small helper executables that ship next to
# the app (the browser extension host and the self updater).
build_go_exec() {
    local version="$1" out="$2" pkg="$3"
    step "go build $pkg -> ${out#$REPO_ROOT/}"
    (cd "$REPO_ROOT" && "$GO_BIN" build -tags nosqlite -ldflags="$(go_ldflags "$version")" -o "$out" "$pkg")
}

# build_go_shared builds the c-shared library that the desktop application
# loads through FFI.
build_go_shared() {
    local version="$1" out="$2" pkg="$3"
    step "go build -buildmode=c-shared $pkg -> ${out#$REPO_ROOT/}"
    mkdir -p "$(dirname "$out")"
    (cd "$REPO_ROOT" && "$GO_BIN" build -tags nosqlite -ldflags="$(go_ldflags "$version")" \
        -buildmode=c-shared -o "$out" "$pkg")
}

# ---------------------------------------------------------------------------
# Android signing preflight
# ---------------------------------------------------------------------------

# check_android_signing verifies that the signing material is present without
# ever printing a password, a keystore path or any other secret.
#
# Only the property names are inspected. The values stay inside Gradle.
check_android_signing() {
    local props="$FLUTTER_DIR/android/local.properties"
    if [[ ! -f "$props" ]]; then
        die "android/local.properties not found, it must hold the signing configuration"
    fi

    local missing=()
    local key
    for key in meglobal.storeFile meglobal.storePassword meglobal.keyAlias meglobal.keyPassword; do
        if ! grep -qE "^${key}[[:space:]]*=[[:space:]]*[^[:space:]]" "$props"; then
            missing+=("$key")
        fi
    done
    if (( ${#missing[@]} > 0 )); then
        die "android/local.properties is missing: ${missing[*]}"
    fi

    # Resolve the keystore path so a typo is reported early. The path itself
    # is not a secret, but it is not printed either.
    local store_file
    store_file="$(sed -n 's/^meglobal\.storeFile[[:space:]]*=[[:space:]]*//p' "$props" | head -n1 | tr -d '\r')"
    local resolved=""
    local candidate
    for candidate in \
        "$FLUTTER_DIR/android/$store_file" \
        "$FLUTTER_DIR/android/app/$store_file" \
        "$store_file"; do
        if [[ -f "$candidate" ]]; then
            resolved="$candidate"
            break
        fi
    done
    if [[ -z "$resolved" ]]; then
        die "the keystore referenced by meglobal.storeFile was not found (checked the android/ and android/app/ directories)"
    fi
    ok "release signing configuration found"
}

# ---------------------------------------------------------------------------
# Artifacts
# ---------------------------------------------------------------------------

# publish_artifact copies a built file into dist/ using the upstream naming
# convention: Gopeed-v<version>-<platform>-<arch>.<ext>
publish_artifact() {
    local src="$1" name="$2"
    mkdir -p "$DIST_DIR"
    local dest="$DIST_DIR/$name"
    cp -f "$src" "$dest"
    ok "$(basename "$dest")"
}

# host_arch maps uname -m onto the architecture names the upstream release
# assets use.
host_arch() {
    case "$(uname -m)" in
        x86_64|amd64) echo "amd64" ;;
        aarch64|arm64) echo "arm64" ;;
        armv7l) echo "arm" ;;
        i386|i686) echo "386" ;;
        *) echo "$(uname -m)" ;;
    esac
}
