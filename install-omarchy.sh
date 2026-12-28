#!/usr/bin/env bash
set -euo pipefail

die() {
    printf '  Error     %s\n' "$*" >&2
    exit 1
}

omarchy_bin="${OMARCHY_PATH:-/usr/share/omarchy}/bin"
[[ -x "$omarchy_bin/omarchy" && -x "$omarchy_bin/omarchy-agent" ]] ||
    die "This installer needs Omarchy's default agent launcher."

local_bin="$HOME/.local/bin"
configure_only=false
if (( $# )); then
    [[ $# == 1 && $1 == --configure-assistant ]] ||
        die "Usage: install-omarchy.sh [--configure-assistant]"
    configure_only=true
fi

install_dir=
if [[ -n ${BASH_SOURCE[0]:-} ]]; then
    install_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
fi
downloaded_installer=
temporary_file=
cleanup() {
    if [[ -n "$downloaded_installer" ]]; then
        rm -f -- "$downloaded_installer"
    fi
    if [[ -n "$temporary_file" ]]; then
        rm -f -- "$temporary_file"
    fi
}
trap cleanup EXIT

add_config_line() {
    local file="$1" backup="$2" comment="$3" line="$4"
    if [[ -f "$file" ]] && grep -Fxq -- "$line" "$file"; then
        return
    fi
    file=$(realpath -- "$file")
    temporary_file=$(mktemp "$(dirname -- "$file")/.federaide-config.XXXXXX")
    if [[ -f "$file" ]]; then
        cp -p -- "$file" "$backup"
        cp -p -- "$file" "$temporary_file"
    fi
    printf '\n%s\n%s\n' "$comment" "$line" >> "$temporary_file"
    mv -fT -- "$temporary_file" "$file"
    temporary_file=
}

if [[ "$configure_only" == true ]]; then
    [[ -x "$local_bin/federaide" ]] || die "FEDERaiDE is missing from $local_bin."
else
    [[ $(uname -m) == x86_64 ]] ||
        die "The native Linux release currently supports x86_64."
    command -v curl >/dev/null || die "curl is required to download the release."

    if [[ -n "$install_dir" && -f "$install_dir/install-curl.sh" ]]; then
        installer="$install_dir/install-curl.sh"
    else
        downloaded_installer=$(mktemp)
        curl -fsSL https://raw.githubusercontent.com/ROCK-LAB-PRIVATE-LIMITED/federaide/main/install-curl.sh \
            -o "$downloaded_installer"
        installer="$downloaded_installer"
    fi
    FEDERAIDE_INSTALL_DIR="$local_bin" sh "$installer"

    printf '  Make FEDERaiDE the default Omarchy assistant? [y/N] ' >&2
    if ( : </dev/tty ) 2>/dev/null; then
        IFS= read -r answer </dev/tty || answer=
    elif [[ -n "$install_dir" ]]; then
        IFS= read -r answer || answer=
    else
        answer=
    fi
    case "$answer" in
        [yY]|[yY][eE][sS]) ;;
        *) exit 0 ;;
    esac
fi

# If Omarchy gains native support for FEDERaiDE, use its non-launching selector.
if "$omarchy_bin/omarchy" default agent --installed federaide >/dev/null 2>&1; then
    "$omarchy_bin/omarchy" default agent --select federaide
    printf '  Default   FEDERaiDE is the Omarchy assistant.\n' >&2
    exit 0
fi

# Omarchy 4.6 moved the first directory on PATH from mise's wrappers to
# its account dispatchers. Install the launchers in both for upgrades.
account_wrappers="$HOME/.local/state/omarchy/agent-accounts/bin"
mise_wrappers="${MISE_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mise}/command-wrappers/bin"
IFS=: read -r -a path_dirs <<< "$PATH"
shim_dir=
for candidate in "$account_wrappers" "$mise_wrappers" "$local_bin"; do
    for dir in "${path_dirs[@]}"; do
        if [[ "$dir" == "$candidate" ]]; then
            shim_dir="$dir"
            break 2
        fi
        if [[ -n "$dir" && ( -x "$dir/omarchy" || -x "$dir/omarchy-agent" ) ]]; then
            break
        fi
    done
done
integration_dir="$HOME/.local/share/federaide/omarchy"
desktop_bin="$integration_dir/bin"
hyprland_config="${XDG_CONFIG_HOME:-$HOME/.config}/hypr/hyprland.lua"
[[ -f "$hyprland_config" ]] ||
    die "FEDERaiDE is installed. Could not find the Omarchy Hyprland config at $hyprland_config."

shim_dirs=("$account_wrappers" "$mise_wrappers" "$desktop_bin")
if [[ "$shim_dir" == "$local_bin" || -L "$local_bin/omarchy" || -L "$local_bin/omarchy-agent" ]]; then
    shim_dirs+=("$local_bin")
fi
legacy_bin="$HOME/.local/share/fedlite/omarchy/bin"
if [[ -L "$legacy_bin/omarchy" || -L "$legacy_bin/omarchy-agent" ]]; then
    shim_dirs+=("$legacy_bin")
fi
launcher="$integration_dir/launch"
agent_file="$HOME/.config/omarchy/defaults/agent"
for dir in "${shim_dirs[@]}"; do
    for name in omarchy omarchy-agent; do
        shim="$dir/$name"
        if [[ -e "$shim" || -L "$shim" ]]; then
            [[ -L "$shim" && ( $(readlink -- "$shim") == "$launcher" || $(readlink -- "$shim") == "$HOME/.local/share/fedlite/omarchy/launch" ) ]] ||
                die "FEDERaiDE is installed. The existing $shim would conflict with its Omarchy launcher."
        fi
    done
done
mkdir -p -- "$integration_dir" "${shim_dirs[@]}" "$(dirname -- "$agent_file")"
temporary_file=$(mktemp "$integration_dir/.launch.XXXXXX")
{
    printf '#!/usr/bin/env bash\nset -euo pipefail\n'
    printf 'installed_omarchy_bin=%q\n' "$omarchy_bin"
    cat <<'LAUNCHER'
omarchy_bin="$installed_omarchy_bin"
if [[ -n ${OMARCHY_PATH:-} && -x "${OMARCHY_PATH%/}/bin/omarchy-agent" ]]; then
    omarchy_bin="${OMARCHY_PATH%/}/bin"
fi
name="${0##*/}"
original_args=("$@")
if [[ "$name" == omarchy ]]; then
    if [[ ${1:-} == default && ${2:-} == agent && ${4:-} == federaide && $# == 4 ]]; then
        case "$3" in
            --installed) [[ -x "$HOME/.local/bin/federaide" ]]; exit ;;
            --select)
                [[ -x "$HOME/.local/bin/federaide" ]] || exit 1
                printf '%s\n' federaide > "$HOME/.config/omarchy/defaults/agent"
                exit ;;
        esac
    fi
    if [[ ${1:-} != agent ]]; then
        exec "$omarchy_bin/$name" "$@"
    fi
    shift
    # Packaged agent subcommands launch omarchy-agent by name.
    export PATH="$HOME/.local/share/federaide/omarchy/bin:$PATH"
fi

agent=
if [[ -f "$HOME/.config/omarchy/defaults/agent" ]]; then
    IFS= read -r agent < "$HOME/.config/omarchy/defaults/agent" || true
fi
launch_dir=
inline=false
check_only=false
app_id=org.omarchy.agent
prompt_args=()
resume_args=()
while (( $# )); do
    case "$1" in
        --inline) inline=true ;;
        --pick|--cli|--gui) ;;
        --dir)
            (( $# >= 2 )) || exit 2
            launch_dir=$2
            shift
            ;;
        --check) check_only=true ;;
        --continue) resume_args=(--resume) ;;
        --agent)
            (( $# >= 2 )) || exec "$omarchy_bin/$name" "${original_args[@]}"
            agent=$2
            shift
            ;;
        --app-id=*) app_id=${1#--app-id=} ;;
        --prompt)
            (( $# >= 2 )) || { printf '%s\n' '--prompt requires text.' >&2; exit 2; }
            prompt_args=(-p "$2")
            shift
            ;;
        *) exec "$omarchy_bin/$name" "${original_args[@]}" ;;
    esac
    shift
done
if [[ "$agent" != federaide ]]; then
    exec "$omarchy_bin/$name" "${original_args[@]}"
fi
federaide="$HOME/.local/bin/federaide"
if [[ "$check_only" == true ]]; then
    [[ -x "$federaide" ]]
    exit
fi
if [[ -n "$launch_dir" ]]; then
    CDPATH="" cd -- "$launch_dir"
elif [[ "$PWD" == "$HOME" && -d "$HOME/Work" ]]; then
    cd -- "$HOME/Work"
fi
command=("$federaide" --workspace "$PWD")
if (( ${#prompt_args[@]} )); then
    command+=("${prompt_args[@]}")
elif (( ${#resume_args[@]} )); then
    command+=("${resume_args[@]}")
fi
if [[ "$inline" == true ]]; then
    exec "${command[@]}"
fi
exec "$omarchy_bin/omarchy-launch-tui" "--app-id=$app_id" "${command[@]}"
LAUNCHER
} > "$temporary_file"
chmod 755 "$temporary_file"
mv -fT -- "$temporary_file" "$launcher"
temporary_file=

for dir in "${shim_dirs[@]}"; do
    for name in omarchy omarchy-agent; do
        shim="$dir/$name"
        if [[ ! -L "$shim" || $(readlink -- "$shim") != "$launcher" ]]; then
            ln -sfn -- "$launcher" "$shim"
        fi
    done
done

# Omarchy prepends its packaged bin directory to Hyprland's PATH.
path_override='hl.env("PATH", os.getenv("HOME") .. "/.local/share/federaide/omarchy/bin:" .. (os.getenv("PATH") or "/usr/local/bin:/usr/bin"))'
add_config_line "$hyprland_config" "$integration_dir/previous-hyprland.lua" \
    "-- FEDERaiDE launcher for Omarchy desktop shortcuts" "$path_override"

# The Omarchy shell runs prompt actions through a Bash login shell. The
# generated Mise and account wrapper directories can be reset by Omarchy.
login_profile="$HOME/.bash_profile"
for profile in "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile"; do
    if [[ -r "$profile" ]]; then
        login_profile="$profile"
        break
    fi
done
add_config_line "$login_profile" "$integration_dir/previous-${login_profile##*/}" \
    "# FEDERaiDE launcher for Omarchy prompt actions" \
    'case "$PATH" in "$HOME/.local/share/federaide/omarchy/bin:"*) ;; *) export PATH="$HOME/.local/share/federaide/omarchy/bin:$PATH" ;; esac'

if [[ -f "$agent_file" ]] && ! grep -qx federaide "$agent_file"; then
    cp -p -- "$agent_file" "$integration_dir/previous-agent"
fi
temporary_file=$(mktemp "$(dirname -- "$agent_file")/.federaide-agent.XXXXXX")
printf '%s\n' federaide > "$temporary_file"
mv -fT -- "$temporary_file" "$agent_file"
temporary_file=
if [[ -n ${HYPRLAND_INSTANCE_SIGNATURE:-} ]]; then
    hyprctl reload config-only >/dev/null || die "FEDERaiDE was selected, but Hyprland could not reload."
    config_errors=$(hyprctl configerrors) || die "Could not check the reloaded Hyprland config."
    [[ -z "${config_errors//[[:space:]]/}" ]] ||
        die "Hyprland reported configuration errors: $config_errors"
fi
printf '  Default   FEDERaiDE is the Omarchy assistant.\n' >&2
