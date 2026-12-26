#!/bin/sh
# Shared bootstrap for Linux, macOS, Android (Termux) and iOS (iSH).
# The selected installer handles platform and architecture detection.
# Read distribution data without evaluating it as shell code.
set -eu

choose_installer() {
    bin=${OMARCHY_PATH:-/usr/share/omarchy}/bin
    if [ -x "$bin/omarchy" ] && [ -x "$bin/omarchy-agent" ]; then
        command -v curl >/dev/null && command -v bash >/dev/null || {
            echo "Omarchy integration needs curl and bash." >&2
            return 1
        }
        echo omarchy
        return
    fi

    id=
    variant=
    for file in /etc/os-release /usr/lib/os-release; do
        [ -r "$file" ] || continue
        while IFS='=' read -r key value; do
            value=${value#\"}
            value=${value%\"}
            value=${value#\'}
            value=${value%\'}
            case "$key" in
                ID) id=$value ;;
                VARIANT_ID) variant=$value ;;
            esac
        done < "$file"
        break
    done
    # Ubuntu flavors can share ID=ubuntu. Prefer an installed tool over any hint.
    case "$id" in
        ubuntu) id=${variant:-ubuntu} ;;
    esac
    case "$id" in
        alpine|debian|ubuntu|kubuntu|xubuntu|ubuntu-mate|linuxmint) set -- wget curl ;;
        arch|manjaro|endeavouros|cachyos|garuda|omarchy|fedora|rocky|almalinux|nixos|kali|raspbian|lubuntu) set -- curl wget ;;
        *) set -- curl wget ;;
    esac
    for tool do
        if command -v "$tool" >/dev/null; then
            echo "$tool"
            return
        fi
    done
    echo "Install curl or wget, then run this command again." >&2
    return 1
}

install_federaide() {
    installer=$(choose_installer) || exit 1
    url=https://raw.githubusercontent.com/ROCK-LAB-PRIVATE-LIMITED/federaide/main/install-$installer.sh
    # Finish the download before executing any of it.
    case "$installer" in
        wget) script=$(wget -qO- "$url") ;;
        *) script=$(curl -fsSL "$url") ;;
    esac
    [ -n "$script" ] || exit 1
    if [ "$installer" = omarchy ]; then
        exec bash -c "$script"
    fi
    exec sh -c "$script"
}

install_federaide
