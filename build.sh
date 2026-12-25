#!/bin/bash

# FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
# Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU Affero General Public License as published
# by the Free Software Foundation, either version 3 of the License, or
# (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU Affero General Public License for more details.
#
# You should have received a copy of the GNU Affero General Public License
# along with this program.  If not, see <https://www.gnu.org/licenses/>.

set -e

OUT_DIR="build"
mkdir -p "$OUT_DIR"

# Parse arguments
BLOATED=false
TARGET="all"

for arg in "$@"; do
    case "$arg" in
        -bloated|--bloated)
            BLOATED=true
            ;;
        *)
            TARGET="$arg"
            ;;
    esac
done

# Configure size optimization flags
COMMON_FLAGS=()
COMMON_LDFLAGS=""

if [ "$BLOATED" = false ]; then
    # Keep the large Office packages compact without changing inlining in the TUI.
    COMMON_FLAGS+=(-trimpath
        -gcflags=github.com/xuri/...=-l
        -gcflags=github.com/F31/go-pptx/v2/...=-l
        -gcflags=github.com/gomutex/godocx/...=-l
        -gcflags=github.com/beevik/etree=-l)
    COMMON_LDFLAGS="-s -w"
    echo "==> Mode: COMPACT (symbols stripped, -trimpath enabled)"
else
    echo "==> Mode: BLOATED (debug symbols retained)"
fi

build_host() {
    echo "==> Building host (federaide)..."
    CGO_ENABLED=0 go build "${COMMON_FLAGS[@]}" \
        ${COMMON_LDFLAGS:+-ldflags="$COMMON_LDFLAGS"} \
        -o "$OUT_DIR/federaide" ./cmd/federaide
}

build_linux_arm() {
    local arch="$1"
    local asset="federaide-linux-$arch"
    echo "==> Building Linux $arch ($asset)..."
    GOOS=linux GOARCH="$arch" GOARM=7 CGO_ENABLED=0 go build "${COMMON_FLAGS[@]}" \
        ${COMMON_LDFLAGS:+-ldflags="$COMMON_LDFLAGS"} \
        -o "$OUT_DIR/$asset" ./cmd/federaide
}

build_win() {
    echo "==> Building Windows amd64 (federaide.exe)..."
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build "${COMMON_FLAGS[@]}" \
        ${COMMON_LDFLAGS:+-ldflags="$COMMON_LDFLAGS"} \
        -o "$OUT_DIR/federaide.exe" ./cmd/federaide
}

build_macos() {
    local arch asset
    for arch in amd64 arm64; do
        asset="federaide-darwin-$arch"
        echo "==> Building macOS $arch ($asset)..."
        GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build "${COMMON_FLAGS[@]}" \
            ${COMMON_LDFLAGS:+-ldflags="$COMMON_LDFLAGS"} \
            -o "$OUT_DIR/$asset" ./cmd/federaide
    done
}

build_android() (
    local arch="$1" compiler ndk_target
    if [ "$arch" = "arm" ]; then
        export GOARM=7
        compiler="${ANDROID_ARM_CC:-}"
        ndk_target=armv7a-linux-androideabi21
    else
        compiler="${ANDROID_CC:-}"
        ndk_target=aarch64-linux-android21
    fi
    if [ -z "$compiler" ]; then
        local ndk="${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-}}"
        if [ -z "$ndk" ]; then
            echo "Set ANDROID_NDK_HOME to the Android NDK directory." >&2
            return 1
        fi
        local host_arch
        host_arch=$(uname -m)
        if [ "$host_arch" = "aarch64" ]; then
            host_arch=arm64
        fi
        compiler="$ndk/toolchains/llvm/prebuilt/linux-$host_arch/bin/$ndk_target-clang"
        if [ ! -x "$compiler" ]; then
            echo "Android NDK compiler not found: $compiler" >&2
            return 1
        fi
    fi

    echo "==> Building Android $arch (federaide-android-$arch)..."
    # Android uses Bionic's DNS resolver through Go's net package.
    GOOS=android GOARCH="$arch" CGO_ENABLED=1 CC="$compiler" \
        CGO_LDFLAGS="${CGO_LDFLAGS:-} -Wl,-z,max-page-size=16384" \
        go build -tags=netcgo "${COMMON_FLAGS[@]}" \
        ${COMMON_LDFLAGS:+-ldflags="$COMMON_LDFLAGS"} \
        -o "$OUT_DIR/federaide-android-$arch" ./cmd/federaide
)

build_iphone() {
    STAMP=$(date -u +%Y%m%d-%H%M%S)
    echo "==> Building iPhone/iSH (federaide-iphone, Stamp=$STAMP)..."

    # iSH can acknowledge MADV_DONTNEED without clearing discarded pages.
    # madvdontneed=0 makes Go zero reused spans itself (including fresh maps).
    # This must be set before runtime startup, including for the helper workers.
    IPHONE_LDFLAGS="-checklinkname=0 -X main.buildStamp=$STAMP -X runtime.godebugDefault=asyncpreemptoff=1,madvdontneed=0"
    if [ "$BLOATED" = false ]; then
        IPHONE_LDFLAGS="-s -w $IPHONE_LDFLAGS"
    fi

    GOEXPERIMENT=nogreenteagc GOOS=linux GOARCH=386 GO386=softfloat CGO_ENABLED=0 \
        go build "${COMMON_FLAGS[@]}" \
        -ldflags="$IPHONE_LDFLAGS" \
        -o "$OUT_DIR/federaide-iphone" ./cmd/iphone
}

build_all() {
    build_host
    build_linux_arm arm64
    build_linux_arm arm
    build_win
    build_macos
    build_android arm64
    build_android arm
    build_iphone
    echo ""
    echo "All builds completed in '$OUT_DIR/'!"
}

# Target selection
case "$TARGET" in
    all)
        build_all
        ;;
    host)
        build_host
        ;;
    linux-arm64)
        build_linux_arm arm64
        ;;
    linux-arm|linux-armv7)
        build_linux_arm arm
        ;;
    win|windows)
        build_win
        ;;
    mac|macos|darwin)
        build_macos
        ;;
    droid|droid64|android-arm64|android)
        build_android arm64
        ;;
    droid32|android-arm|android-armv7)
        build_android arm
        ;;
    iphone|ish)
        build_iphone
        ;;
    clean)
        echo "Cleaning $OUT_DIR..."
        rm -rf "$OUT_DIR"
        ;;
    *)
        echo "Usage: $0 [all|host|linux-arm64|linux-arm|win|macos|android-arm64|android-arm|iphone|clean] [-bloated]"
        exit 1
        ;;
esac
