#!/usr/bin/env bash
#
# Local release build for Gopeed.
#
# Builds the same artifacts the upstream CI pipeline builds, on the local
# machine:
#
#   android   release APKs (universal + per ABI)
#   linux     AppImage, deb and rpm
#   macos     .dmg (arm64 / amd64 / universal)
#   windows   Inno Setup installer (.exe) and a portable .zip
#
# The produced files are copied to dist/ with the upstream naming convention.
#
# Usage:
#   ./scripts/build.sh <target> [options]
#
# Run "./scripts/build.sh --help" for the full option list.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

# ---------------------------------------------------------------------------
# Options
# ---------------------------------------------------------------------------

TARGET=""
BUILD_MODE="release"
WITH_ANALYTICS="0"
DO_CLEAN="0"
ANDROID_SIGN="1"
ANDROID_SPLIT="1"
VERSION_OVERRIDE=""

usage() {
    cat <<'EOF'
Gopeed local release build

Usage:
  ./scripts/build.sh <target> [options]

Targets:
  android     Android release APKs
  linux       Linux AppImage / deb / rpm
  macos       macOS .dmg
  windows     Windows installer .exe and portable .zip
  all         every target that the current host can build

Options:
  --version <x.y.z>   Version to stamp in the binaries.
                      Defaults to the version in ui/flutter/pubspec.yaml.
                      The +build suffix is used as the build number.
  --debug             Build the debug variant instead of release.
  --with-analytics    Embed the GA4 telemetry defines. Off by default, and
                      the build then reports nothing at all. Needs
                      GA4_MEASUREMENT_ID and GA4_API_SECRET in the
                      environment.
  --no-sign           Android only: do not sign the release build, the
                      Gradle build falls back to the debug key.
  --no-split          Android only: only build the universal APK.
  --clean             Remove the build output before starting.
  -h, --help          Show this help.

Environment:
  FLUTTER             Path to the flutter binary.
  GO                  Path to the go binary.
  ANDROID_HOME        Path to the Android SDK.
  JAVA_HOME           Path to a JDK 17 installation.
  VERSION             Same as --version.
  GA4_MEASUREMENT_ID  Only used together with --with-analytics.
  GA4_API_SECRET      Only used together with --with-analytics.

Notes:
  * The Android release signing material is read by Gradle from
    ui/flutter/android/local.properties. The build scripts never read the
    passwords and never copy them into the environment or into the shell
    history.
  * Every target except android needs the native toolchain of that platform.
    Building macOS requires macOS, building Windows requires Windows.
EOF
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        android|linux|macos|windows|all)
            TARGET="$1"; shift ;;
        --version)
            VERSION_OVERRIDE="${2:-}"; [[ -n "$VERSION_OVERRIDE" ]] || die "--version needs a value"
            shift 2 ;;
        --debug) BUILD_MODE="debug"; shift ;;
        --with-analytics) WITH_ANALYTICS="1"; shift ;;
        --no-sign) ANDROID_SIGN="0"; shift ;;
        --no-split) ANDROID_SPLIT="0"; shift ;;
        --clean) DO_CLEAN="1"; shift ;;
        -h|--help) usage; exit 0 ;;
        *) die "unknown option '$1'. Run with --help." ;;
    esac
done

[[ -z "$TARGET" ]] && { usage; exit 1; }

[[ -n "$VERSION_OVERRIDE" ]] && export VERSION="$VERSION_OVERRIDE"

# ---------------------------------------------------------------------------
# Toolchain
# ---------------------------------------------------------------------------

FLUTTER_BIN="$(resolve_flutter)" || die "flutter not found. Install it or set FLUTTER=/path/to/flutter."
GO_BIN="$(resolve_go)" || die "go not found. Install it or set GO=/path/to/go."
export FLUTTER_BIN GO_BIN

read -r VERSION_NAME VERSION_BUILD <<<"$(split_version "$(resolve_version)")"
export VERSION_NAME VERSION_BUILD

log "Gopeed build"
step "target      : $TARGET ($BUILD_MODE)"
step "version     : $VERSION_NAME${VERSION_BUILD:+ (build $VERSION_BUILD)}"
step "flutter     : $FLUTTER_BIN"
step "go          : $GO_BIN"
step "analytics   : $([[ "$WITH_ANALYTICS" == "1" ]] && echo "ENABLED" || echo "disabled")"
[[ -n "${GA4_MEASUREMENT_ID:-}" || -z "${GA4_API_SECRET:-}" ]] || true
export WITH_ANALYTICS

check_flutter_version "$FLUTTER_BIN"

if [[ "$DO_CLEAN" == "1" ]]; then
    log "cleaning"
    rm -rf "$FLUTTER_DIR/build" "$FLUTTER_DIR/.dart_tool" "$DIST_DIR"
    ok "cleaned"
fi

mkdir -p "$DIST_DIR"

# ---------------------------------------------------------------------------
# Targets
# ---------------------------------------------------------------------------

build_android() {
    require_cmd java "Install a JDK 17 (for example Zulu or Temurin)."

    # Pin the JDK. Without this the Kotlin Gradle plugin picks the highest
    # JDK installed on the machine, and the JVM target of the plugin modules
    # no longer matches the one the app module sets.
    local jdk17
    jdk17="$(resolve_jdk17)" || die "a JDK 17 was not found. Install one or point JDK17_HOME at it."
    export JAVA_HOME="$jdk17"
    export PATH="$JAVA_HOME/bin:$PATH"
    step "jdk 17      : $JAVA_HOME"

    local sdk
    sdk="$(resolve_android_sdk)" || die "the Android SDK was not found. Set ANDROID_HOME."
    export ANDROID_HOME="$sdk"
    export ANDROID_SDK_ROOT="$sdk"
    step "android sdk : $sdk"

    local -a gradle_env=()
    mapfile -t gradle_env < <(gradle_jdk_env "$JAVA_HOME")

    step "stopping the Gradle daemons so the pinned JDK takes effect"
    stop_gradle_daemons

    local gradle_props_backup
    local unsigned_flag="1"
    [[ "$ANDROID_SIGN" == "1" ]] && unsigned_flag="0"
    gradle_props_backup="$(pin_gradle_toolchain "$JAVA_HOME" "$unsigned_flag")"
    restore_gradle() { restore_gradle_toolchain "$gradle_props_backup"; }
    trap restore_gradle EXIT

    if [[ "$ANDROID_SIGN" == "1" ]]; then
        check_android_signing
    else
        warn "signing disabled, the release build will use the debug key"
    fi

    log "android: building the Go library"
    require_cmd go
    if ! command -v gomobile >/dev/null 2>&1; then
        step "installing gomobile"
        "$GO_BIN" install golang.org/x/mobile/cmd/gomobile@latest
        export PATH="$("$GO_BIN" env GOPATH)/bin:$PATH"
    fi
    if [[ ! -d "${ANDROID_HOME}/ndk" ]]; then
        die "no NDK found under $ANDROID_HOME. Install it from the SDK manager."
    fi
    gomobile init >/dev/null 2>&1 || true

    step "gomobile bind -> ui/flutter/android/app/libs/libgopeed.aar"
    rm -f "$FLUTTER_DIR/android/app/libs/libgopeed.aar"
    # gomobile pulls golang.org/x/mobile into the module graph and rewrites
    # go.mod/go.sum. Keep the repository files as they were.
    local go_mod_backup=""
    local go_sum_backup=""
    go_mod_backup="$(mktemp)"
    go_sum_backup="$(mktemp)"
    cp "$REPO_ROOT/go.mod" "$go_mod_backup"
    cp "$REPO_ROOT/go.sum" "$go_sum_backup"
    restore_go_module() {
        cp "$go_mod_backup" "$REPO_ROOT/go.mod"
        cp "$go_sum_backup" "$REPO_ROOT/go.sum"
        rm -f "$go_mod_backup" "$go_sum_backup"
    }
    trap restore_go_module EXIT
    (cd "$REPO_ROOT" && gomobile bind -tags nosqlite \
        -ldflags="-w -s -checklinkname=0 -X github.com/GopeedLab/gopeed/pkg/base.Version=$VERSION_NAME" \
        -o ui/flutter/android/app/libs/libgopeed.aar \
        -target=android -androidapi 21 -javapkg=com.gopeed \
        github.com/GopeedLab/gopeed/bind/mobile)
    restore_go_module
    trap - EXIT

    log "android: flutter build apk"
    local defines=()
    mapfile -t defines < <(dart_defines androidApk)
    local flavor_args=()
    [[ "$BUILD_MODE" == "debug" ]] && flavor_args+=(--debug)

    (cd "$FLUTTER_DIR" && env "${gradle_env[@]}" "$FLUTTER_BIN" build apk "${flavor_args[@]}" "${defines[@]}" \
        --build-name "$VERSION_NAME" ${VERSION_BUILD:+--build-number "$VERSION_BUILD"})
    if [[ "$ANDROID_SPLIT" == "1" ]]; then
        (cd "$FLUTTER_DIR" && env "${gradle_env[@]}" "$FLUTTER_BIN" build apk --split-per-abi "${flavor_args[@]}" "${defines[@]}" \
            --build-name "$VERSION_NAME" ${VERSION_BUILD:+--build-number "$VERSION_BUILD"})
    fi

    local apk_dir="$FLUTTER_DIR/build/app/outputs/flutter-apk"
    local tag="v$VERSION_NAME"
    if [[ "$ANDROID_SPLIT" == "1" ]]; then
        publish_artifact "$apk_dir/app-armeabi-v7a-release.apk" "Gopeed-$tag-android-armeabi-v7a.apk"
        publish_artifact "$apk_dir/app-arm64-v8a-release.apk" "Gopeed-$tag-android-arm64-v8a.apk"
        publish_artifact "$apk_dir/app-x86_64-release.apk" "Gopeed-$tag-android-x86_64.apk"
    fi
    publish_artifact "$apk_dir/app-release.apk" "Gopeed-$tag-android.apk"

    restore_gradle
    trap - EXIT
}

build_linux() {
    [[ "$(uname -s)" == "Linux" ]] || die "the linux target has to be built on Linux"

    log "linux: checking the native dependencies"
    local missing=()
    pkg-config --exists gtk+-3.0 || missing+=("gtk+-3.0")
    pkg-config --exists webkit2gtk-4.1 || missing+=("webkit2gtk-4.1")
    if (( ${#missing[@]} > 0 )); then
        die "missing development packages: ${missing[*]}. On Debian/Ubuntu install libgtk-3-dev and libwebkit2gtk-4.1-dev (webkit2gtk 4.1 needs Ubuntu 22.04 or newer)."
    fi
    require_cmd cmake
    require_cmd ninja

    log "linux: building the Go library"
    build_go_shared "$VERSION_NAME" "$FLUTTER_DIR/linux/bundle/lib/libgopeed.so" \
        github.com/GopeedLab/gopeed/bind/desktop
    build_go_exec "$VERSION_NAME" "$FLUTTER_DIR/assets/exec/host" github.com/GopeedLab/gopeed/cmd/host
    build_go_exec "$VERSION_NAME" "$FLUTTER_DIR/assets/exec/updater" github.com/GopeedLab/gopeed/cmd/updater

    log "linux: packaging"
    local rpm_arch
    rpm_arch="$(host_arch)"
    mkdir -p "$FLUTTER_DIR/linux/packaging/rpm"
    cat > "$FLUTTER_DIR/linux/packaging/rpm/make_config.yaml" <<EOF
display_name: Gopeed
icon: assets/icon/icon.svg
summary: High speed downloader.
description: A high speed downloader that supports all platforms.
group: Applications/Internet
license: GPL-3.0
url: https://github.com/GopeedLab/gopeed
vendor: GopeedLab
maintainer: GopeedLab <support@gopeed.com>
dependencies:
    - webkit2gtk4.1
    - gtk3
build_arch: $rpm_arch
EOF

    # flutter_distributor drives the AppImage, deb and rpm targets. The
    # option file mirrors the one the upstream pipeline uses.
    if ! command -v flutter_distributor >/dev/null 2>&1; then
        step "installing flutter_distributor"
        "$FLUTTER_BIN" pub global activate -sgit https://github.com/GopeedLab/flutter_distributor.git \
            --git-path packages/flutter_distributor
        export PATH="$HOME/.pub-cache/bin:$PATH"
    fi

    local options_file="$FLUTTER_DIR/distribute_options.yaml"
    cat > "$options_file" <<EOF
output: dist/
releases:
  - name: linux
    jobs:
      - name: appimage
        package:
          platform: linux
          target: appimage
          build_args:
            dart-define:
              UPDATE_CHANNEL: linuxAppImage
      - name: deb
        package:
          platform: linux
          target: deb
          build_args:
            dart-define:
              UPDATE_CHANNEL: linuxDeb
      - name: rpm
        package:
          platform: linux
          target: rpm
          build_args:
            dart-define:
              UPDATE_CHANNEL: linuxRpm
EOF
    rm -rf "$FLUTTER_DIR/dist"
    (cd "$FLUTTER_DIR" && flutter_distributor release --name linux)
    rm -f "$options_file"

    local tag="v$VERSION_NAME"
    local arch
    arch="$(host_arch)"
    local src
    for src in $(find "$FLUTTER_DIR/dist" -name "*.AppImage" -type f 2>/dev/null); do
        publish_artifact "$src" "Gopeed-$tag-linux-$arch.AppImage"
    done
    for src in $(find "$FLUTTER_DIR/dist" -name "*.deb" -type f 2>/dev/null); do
        publish_artifact "$src" "Gopeed-$tag-linux-$arch.deb"
    done
    for src in $(find "$FLUTTER_DIR/dist" -name "*.rpm" -type f 2>/dev/null); do
        publish_artifact "$src" "Gopeed-$tag-linux-$arch.rpm"
    done
}

build_macos() {
    [[ "$(uname -s)" == "Darwin" ]] || die "the macos target has to be built on macOS"

    export MACOSX_DEPLOYMENT_TARGET="${MACOSX_DEPLOYMENT_TARGET:-13.0}"
    export CGO_CFLAGS="-O2 -g -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
    export CGO_CXXFLAGS="-O2 -g -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"

    log "macos: building the Go library"
    build_go_shared "$VERSION_NAME" "$FLUTTER_DIR/macos/Frameworks/libgopeed.dylib" \
        github.com/GopeedLab/gopeed/bind/desktop
    build_go_exec "$VERSION_NAME" "$FLUTTER_DIR/assets/exec/host" github.com/GopeedLab/gopeed/cmd/host
    build_go_exec "$VERSION_NAME" "$FLUTTER_DIR/assets/exec/updater" github.com/GopeedLab/gopeed/cmd/updater

    log "macos: flutter build macos"
    local defines=()
    mapfile -t defines < <(dart_defines macosDmg)
    (cd "$FLUTTER_DIR" && "$FLUTTER_BIN" build macos "${defines[@]}" \
        --build-name "$VERSION_NAME" ${VERSION_BUILD:+--build-number "$VERSION_BUILD"})

    log "macos: building the dmg"
    require_cmd npm "Install node.js to get appdmg."
    if ! command -v appdmg >/dev/null 2>&1; then
        step "installing appdmg"
        npm install -g appdmg >/dev/null 2>&1 || die "npm install -g appdmg failed"
    fi
    local release_dir="$FLUTTER_DIR/build/macos/Build/Products/Release"
    cat > "$release_dir/appdmg.json" <<'EOF'
{
  "title": "Gopeed",
  "icon": "Gopeed.app/Contents/Resources/AppIcon.icns",
  "contents": [
    { "x": 448, "y": 344, "type": "link", "path": "/Applications" },
    { "x": 192, "y": 344, "type": "file", "path": "Gopeed.app" }
  ]
}
EOF
    (cd "$release_dir" && mkdir -p dist && appdmg appdmg.json "dist/Gopeed-v$VERSION_NAME-macos.dmg")

    publish_artifact "$release_dir/dist/Gopeed-v$VERSION_NAME-macos.dmg" \
        "Gopeed-v$VERSION_NAME-macos-$(host_arch).dmg"
}

build_windows() {
    [[ "$(uname -s)" =~ MINGW|MSYS|CYGWIN|Windows ]] || \
        die "the windows target has to be built on Windows (or under WSL with the Windows toolchain)"

    log "windows: building the Go library"
    build_go_shared "$VERSION_NAME" "$FLUTTER_DIR/windows/libgopeed.dll" \
        github.com/GopeedLab/gopeed/bind/desktop
    build_go_exec "$VERSION_NAME" "$FLUTTER_DIR/assets/exec/host.exe" github.com/GopeedLab/gopeed/cmd/host
    build_go_exec "$VERSION_NAME" "$FLUTTER_DIR/assets/exec/updater.exe" github.com/GopeedLab/gopeed/cmd/updater

    log "windows: flutter build windows"
    local defines=()
    mapfile -t defines < <(dart_defines windowsInstaller)
    (cd "$FLUTTER_DIR" && "$FLUTTER_BIN" build windows "${defines[@]}" \
        --build-name "$VERSION_NAME" ${VERSION_BUILD:+--build-number "$VERSION_BUILD"})

    local release_dir="$FLUTTER_DIR/build/windows/x64/runner/Release"
    [[ -d "$release_dir" ]] || release_dir="$FLUTTER_DIR/build/windows/arm64/runner/Release"
    local tag="v$VERSION_NAME"
    local arch="x64"
    [[ "$release_dir" == *arm64* ]] && arch="arm64"

    log "windows: collecting the runtime libraries"
    local system="$SYSTEMROOT/System32"
    local dll
    for dll in msvcp140.dll vcruntime140.dll vcruntime140_1.dll; do
        [[ -f "$system/$dll" ]] && cp -f "$system/$dll" "$release_dir/" || \
            warn "$dll not found in $system"
    done
    if [[ "$arch" == "x64" ]]; then
        local cc
        cc="$("$GO_BIN" env CC)"
        for dll in libstdc++-6.dll libgcc_s_seh-1.dll libwinpthread-1.dll; do
            local runtime
            runtime="$("$cc" "-print-file-name=$dll" 2>/dev/null || true)"
            if [[ -f "$runtime" ]]; then
                cp -f "$runtime" "$release_dir/"
            elif [[ -f "$(dirname "$cc")/$dll" ]]; then
                cp -f "$(dirname "$cc")/$dll" "$release_dir/"
            else
                warn "the MinGW runtime $dll was not found"
            fi
        done
    fi

    log "windows: building the installer"
    require_cmd iscc "Install Inno Setup 6 and make sure iscc.exe is on PATH."
    local iss_dir="$FLUTTER_DIR/build/windows"
    mkdir -p "$iss_dir"
    cat > "$iss_dir/setup.iss" <<EOF
; Script generated for the local release build.
#define MyAppName "Gopeed"
#define MyAppVersion "$VERSION_NAME"
#define MyAppPublisher "GopeedLab"
#define MyAppURL "https://gopeed.com"
#define MyAppExeName "gopeed.exe"

[Setup]
AppId={{5960F34D-1E42-402C-8C85-DE2FF24CBAE4}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppPublisher={#MyAppPublisher}
AppPublisherURL={#MyAppURL}
AppSupportURL={#MyAppURL}
AppUpdatesURL={#MyAppURL}
DefaultDirName={autopf}\gopeed
DisableProgramGroupPage=yes
LicenseFile=..\..\..\..\LICENSE
PrivilegesRequired=lowest
OutputBaseFilename=gopeed
SetupIconFile=..\..\assets\icon\icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
Compression=lzma
SolidCompression=yes
WizardStyle=modern
LanguageDetectionMethod=uilanguage
ShowLanguageDialog=yes
CloseApplications=force

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"
Name: "chinesesimplified"; MessagesFile: "compiler:Languages\ChineseSimplified.isl"

[Files]
Source: ".\\$arch\\runner\\Release\\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs;

[UninstallDelete]
Type: filesanddirs; Name: "{app}"

[Icons]
Name: "{autoprograms}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "{cm:LaunchProgram,{#StringChange(MyAppName, '&', '&&')}}"; Flags: nowait postinstall skipifsilent
EOF
    (cd "$iss_dir" && iscc.exe setup.iss)

    publish_artifact "$iss_dir/Output/gopeed.exe" "Gopeed-$tag-windows-$arch.exe"

    log "windows: building the portable archive"
    local portable_dir="$FLUTTER_DIR/build/windows/Output"
    mkdir -p "$portable_dir"
    (cd "$release_dir" && zip -qr "$portable_dir/Gopeed-$tag-windows-$arch-portable.zip" .)
    publish_artifact "$portable_dir/Gopeed-$tag-windows-$arch-portable.zip" \
        "Gopeed-$tag-windows-$arch-portable.zip"
}

# ---------------------------------------------------------------------------
# Dispatch
# ---------------------------------------------------------------------------

case "$TARGET" in
    android) build_android ;;
    linux)   build_linux ;;
    macos)   build_macos ;;
    windows) build_windows ;;
    all)
        log "building every target the current host supports"
        case "$(uname -s)" in
            Linux)
                build_linux
                if [[ "${ANDROID_SDK_ROOT:-}${ANDROID_HOME:-}" != "" ]] || [[ -d "$HOME/Android/Sdk" ]]; then
                    build_android
                else
                    warn "no Android SDK found, skipping the android target"
                fi
                ;;
            Darwin)
                build_macos
                ;;
            *)
                warn "unsupported host $(uname -s), only the android target can be built here" ;;
        esac
        ;;
esac

log "done"
step "artifacts in $DIST_DIR"
ls -1 "$DIST_DIR" 2>/dev/null | sed 's/^/    /'
