#!/usr/bin/env bash
# Exercise an upgrade without touching the user's desktop or downloading a release.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
export HOME="$tmp/home" OMARCHY_PATH="$tmp/omarchy"
export PATH="$HOME/.local/bin:$OMARCHY_PATH/bin:/usr/bin:/bin"
unset HYPRLAND_INSTANCE_SIGNATURE MISE_DATA_DIR XDG_CONFIG_HOME XDG_DATA_HOME
mkdir -p "$HOME/.local/bin" "$OMARCHY_PATH/bin" "$HOME/.config/hypr" "$HOME/.config/omarchy/defaults" "$HOME/a folder"
touch "$HOME/.config/hypr/hyprland.lua" "$HOME/.bash_profile"
printf 'fedlite\n' > "$HOME/.config/omarchy/defaults/agent"
for name in omarchy omarchy-agent; do
    printf '#!/bin/bash\nexit 23\n' > "$OMARCHY_PATH/bin/$name"
    ln -s "$HOME/.local/share/fedlite/omarchy/launch" "$HOME/.local/bin/$name"
done
printf '#!/bin/bash\nprintf "%%s\\n" "$@"\n' > "$HOME/.local/bin/federaide"
printf '#!/bin/bash\nshift\nexec "$@"\n' > "$OMARCHY_PATH/bin/omarchy-launch-tui"
chmod +x "$OMARCHY_PATH"/bin/* "$HOME/.local/bin/federaide"
# macOS lacks GNU mv -T. The fixture never moves directories.
if [[ $(uname) == Darwin ]]; then
    printf '#!/bin/bash\nshift\nexec /bin/mv -f "$@"\n' > "$HOME/.local/bin/mv"
    chmod +x "$HOME/.local/bin/mv"
fi
for pass in first repeat; do
    bash install-omarchy.sh --configure-assistant
    grep -qx federaide "$HOME/.config/omarchy/defaults/agent"
    grep -qx fedlite "$HOME/.local/share/federaide/omarchy/previous-agent"
    omarchy default agent --installed federaide
    omarchy agent --check
    expected=$(printf '%s\n' --workspace "$HOME/a folder" -p 'test prompt')
    [[ $(omarchy agent --cli --dir "$HOME/a folder" --prompt 'test prompt') == "$expected" ]]
    [[ $(omarchy-agent --inline --dir "$HOME/a folder" --prompt 'test prompt') == "$expected" ]]
    rc=0
    omarchy agent --agent codex || rc=$?
    [[ $rc == 23 ]]
done
