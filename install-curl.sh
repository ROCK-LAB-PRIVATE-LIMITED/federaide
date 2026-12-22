#!/bin/sh
set -e

REPO="ROCK-LAB-PRIVATE-LIMITED/federaide-lite"
BINARY_NAME="fedlite"

interactive=0
accent= brand= green= red= reset=
if [ -t 2 ] && [ "${TERM:-dumb}" != dumb ]; then
    interactive=1
    if [ -z "${NO_COLOR:-}" ]; then
        accent=$(printf '\033[1;36m')
        brand=$(printf '\033[1;35m')
        green=$(printf '\033[1;32m')
        red=$(printf '\033[1;31m')
        reset=$(printf '\033[0m')
    fi
fi

status() {
    printf '  %s%-9s%s %s\n' "$1" "$2" "$reset" "$3" >&2
}

die() {
    status "$red" "Error" "$1"
    exit 1
}

download_pid=
TMP_DEST=
cleanup() {
    if [ -n "$download_pid" ]; then
        kill "$download_pid" 2>/dev/null || :
        wait "$download_pid" 2>/dev/null || :
        printf '\r\033[K' >&2
    fi
    if [ -n "$TMP_DEST" ]; then
        rm -f "$TMP_DEST"
    fi
}
trap cleanup 0
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

asset_bytes() {
    # Match the download URL and size from the same JSON object.
    awk -v wanted="\"$1\"" '
        {
            while (match($0, /"([^"\\]|\\.)*"|[{}:]|[0-9]+/)) {
                token = substr($0, RSTART, RLENGTH)
                $0 = substr($0, RSTART + RLENGTH)
                if (token == "{") {
                    depth++
                } else if (token == "}") {
                    if (url[depth] == wanted && size[depth] != "") {
                        print size[depth]
                        exit
                    }
                    delete url[depth]
                    delete size[depth]
                    depth--
                } else if (token == ":") {
                    key = previous
                } else if (previous == ":" && key == "\"browser_download_url\"") {
                    url[depth] = token
                } else if (previous == ":" && key == "\"size\"" && token ~ /^[0-9]+$/) {
                    size[depth] = token
                }
                previous = token
            }
        }
    '
}

format_size() {
    LC_ALL=C awk -v bytes="$1" 'BEGIN {
        if (bytes >= 1073741824) printf "%.1f GiB", bytes / 1073741824
        else if (bytes >= 1048576) printf "%.1f MiB", bytes / 1048576
        else if (bytes >= 1024) printf "%.1f KiB", bytes / 1024
        else printf "%d B", bytes
    }'
}

download() {
    if [ "$interactive" -eq 0 ]; then
        "$@"
        return
    fi

    "$@" &
    download_pid=$!
    while kill -0 "$download_pid" 2>/dev/null; do
        for frame in '|' '/' '-' '\'; do
            kill -0 "$download_pid" 2>/dev/null || break
            printf '\r\033[K  %s%s%s Downloading %s' "$accent" "$frame" "$reset" "$RELEASE_TAG${DOWNLOAD_SIZE:+  |  $DOWNLOAD_SIZE}" >&2
            sleep 0.12 2>/dev/null || sleep 1
        done
    done
    result=0
    wait "$download_pid" || result=$?
    download_pid=
    printf '\r\033[K' >&2
    return "$result"
}

printf '\n  %sFEDERaiDE-Lite%s\n  %sRock Lab Private Limited%s\n\n' "$accent" "$reset" "$brand" "$reset" >&2

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m | tr '[:upper:]' '[:lower:]')"
TARGET_ASSET=""

# 1. Detect device / architecture
if [ -d "/data/data/com.termux" ] || [ -n "$TERMUX_VERSION" ]; then
    # The Termux userspace can be 32-bit even when the kernel is 64-bit.
    ANDROID_ARCH=$(dpkg --print-architecture 2>/dev/null) || ANDROID_ARCH="$ARCH"
    case "$ANDROID_ARCH" in
        aarch64|arm64) TARGET_ASSET="fedlite-android-arm64" ;;
        arm|armhf|armv7l|armv8l) TARGET_ASSET="fedlite-android-arm" ;;
        *) die "Unsupported Android architecture: $ANDROID_ARCH" ;;
    esac
elif [ -f "/proc/ish/version" ] || grep -qi "ish" /proc/version 2>/dev/null; then
    TARGET_ASSET="fedlite-iphone"
else
    case "$OS" in
        linux)
            case "$ARCH" in
                x86_64|amd64) TARGET_ASSET="fedlite" ;;
                i386|i686) TARGET_ASSET="fedlite-iphone" ;;
                aarch64|arm64)
                    if [ "$(getconf LONG_BIT 2>/dev/null)" = 32 ]; then
                        TARGET_ASSET="fedlite-linux-arm"
                    else
                        TARGET_ASSET="fedlite-linux-arm64"
                    fi
                    ;;
                armv7l|armv8l|armhf) TARGET_ASSET="fedlite-linux-arm" ;;
                *) die "Unsupported Linux architecture: $ARCH" ;;
            esac
            ;;
        darwin)
            case "$ARCH" in
                x86_64|amd64) TARGET_ASSET="fedlite-darwin-amd64" ;;
                aarch64|arm64) TARGET_ASSET="fedlite-darwin-arm64" ;;
                *) die "Unsupported macOS architecture: $ARCH" ;;
            esac
            ;;
        *)
            die "Unsupported OS: $OS"
            ;;
    esac
fi

RELEASE_API="https://api.github.com/repos/$REPO/releases/latest"
status "$accent" "Release" "Checking GitHub for the latest version"
if ! RELEASE_JSON=$(curl -fsSL "$RELEASE_API"); then
    die "Could not look up the latest fedlite release."
fi
RELEASE_TAG=$(printf '%s\n' "$RELEASE_JSON" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
case "$RELEASE_TAG" in
    ''|*[!a-zA-Z0-9._+-]*) die "Invalid fedlite release tag." ;;
esac
RELEASE_URL="https://github.com/$REPO/releases/download/$RELEASE_TAG"
VERSIONED_ASSET="$TARGET_ASSET-$RELEASE_TAG"
# Older releases used the unversioned asset name.
case "$RELEASE_JSON" in
    *"\"$RELEASE_URL/$VERSIONED_ASSET\""*) TARGET_ASSET="$VERSIONED_ASSET" ;;
    *"\"$RELEASE_URL/$TARGET_ASSET\""*) ;;
    *) die "No fedlite $RELEASE_TAG download for $TARGET_ASSET." ;;
esac
DOWNLOAD_URL="$RELEASE_URL/$TARGET_ASSET"
DOWNLOAD_SIZE=
ASSET_BYTES=$(printf '%s\n' "$RELEASE_JSON" | asset_bytes "$DOWNLOAD_URL")
if [ -n "$ASSET_BYTES" ]; then
    DOWNLOAD_SIZE=$(format_size "$ASSET_BYTES")
fi

# 2. Pick the best directory already present in $PATH
INSTALL_DIR="${FEDLITE_INSTALL_DIR:-}"

if [ -n "$INSTALL_DIR" ]; then
    case "$INSTALL_DIR" in
        /*) ;;
        *) die "FEDLITE_INSTALL_DIR must be an absolute path." ;;
    esac
    mkdir -p "$INSTALL_DIR" || die "Could not create $INSTALL_DIR."
elif [ -n "$PREFIX" ] && [ -d "$PREFIX/bin" ] && [ -w "$PREFIX/bin" ]; then
    INSTALL_DIR="$PREFIX/bin"
elif [ -w "/usr/local/bin" ]; then
    INSTALL_DIR="/usr/local/bin"
elif [ "$(id -u)" = "0" ] && [ -d "/usr/local/bin" ]; then
    INSTALL_DIR="/usr/local/bin"
else
    # Scan existing $PATH for any writable user directory
    IFS=':'
    for dir in $PATH; do
        if [ -n "$dir" ] && [ -d "$dir" ] && [ -w "$dir" ] && [ "$dir" != "." ]; then
            case "$dir" in
                */.local/bin|*/bin|/usr/local/bin)
                    INSTALL_DIR="$dir"
                    break
                    ;;
            esac
        fi
    done
    unset IFS
fi

# Fallback: create ~/.local/bin and ensure it gets exported
NEEDS_PATH_EXPORT=0
if [ -z "$INSTALL_DIR" ]; then
    INSTALL_DIR="$HOME/.local/bin"
    mkdir -p "$INSTALL_DIR"
    case ":$PATH:" in
        *":$INSTALL_DIR:"*) ;;
        *) NEEDS_PATH_EXPORT=1 ;;
    esac
fi

DEST="$INSTALL_DIR/$BINARY_NAME"
TMP_DEST=$(mktemp "$DEST.tmp.XXXXXX") || die "Could not create a temporary file in $INSTALL_DIR."

status "$accent" "Download" "$RELEASE_TAG  |  $TARGET_ASSET${DOWNLOAD_SIZE:+  |  $DOWNLOAD_SIZE}"
download curl -fsSL "$DOWNLOAD_URL" -o "$TMP_DEST" || die "Could not download fedlite $RELEASE_TAG."
if [ -z "$DOWNLOAD_SIZE" ]; then
    status "$accent" "Size" "$(format_size "$(wc -c < "$TMP_DEST")")"
fi
chmod +x "$TMP_DEST" && mv -f "$TMP_DEST" "$DEST" || die "Could not install fedlite at $DEST."
TMP_DEST=

# 3. Ensure persistence in current and future sessions
if [ "$NEEDS_PATH_EXPORT" -eq 1 ]; then
    EXPORT_CMD="export PATH=\"$INSTALL_DIR:\$PATH\""
    for rc in "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.profile"; do
        if [ -f "$rc" ]; then
            if ! grep -q "$INSTALL_DIR" "$rc" 2>/dev/null; then
                printf "\n# Added by fedlite installer\n%s\n" "$EXPORT_CMD" >> "$rc"
            fi
        fi
    done
    # Make available immediately in this subshell/environment
    export PATH="$INSTALL_DIR:$PATH"
fi

printf '\n' >&2
status "$green" "Installed" "fedlite $RELEASE_TAG"
status "$accent" "Location" "$DEST"
status "$accent" "Launch" "fedlite"
printf '\n' >&2
