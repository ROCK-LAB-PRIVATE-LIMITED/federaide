# FEDERaiDE-Lite (`fedlite`)

> A lightweight, beautiful TUI swarm harness that runs (almost) everywhere—from Linux servers and macOS, to Windows workstations, Android (Termux), and iOS (iSH).

---

## Quick Install

After running any of these commands, you can immediately launch `fedlite` from anywhere.

### Linux / macOS / Android (Termux) / iOS (iSH)

**Using `curl`:**
```bash
curl -fsSL https://raw.githubusercontent.com/ROCK-LAB-PRIVATE-LIMITED/federaide-lite/main/install-curl.sh | sh
```

**Using `wget`:**
```bash
wget -qO- https://raw.githubusercontent.com/ROCK-LAB-PRIVATE-LIMITED/federaide-lite/main/install-wget.sh | sh
```

---

### Windows (PowerShell)

Open PowerShell and run:
```powershell
irm https://raw.githubusercontent.com/ROCK-LAB-PRIVATE-LIMITED/federaide-lite/main/install.sh | iex
```

---

## Getting Started

Once installed, simply start the harness:

```bash
fedlite
```

**Ctrl+Q** quits from any screen. In chat, **Ctrl+A** cancels the active prompt
or clears an unsent draft, and **Ctrl+C** copies the last agent reply.
**Esc** jumps to the latest message in the desktop and Termux chat viewport.

When an agent runs a shell command inside a Git working tree, the live chat
can show added, modified, and deleted files. New text files can show line
counts at any size. Tracked files that started clean can show counts when
both versions are 1 MiB or smaller. When the summary reaches its work budget,
it shows the filename alone. Git-ignored files and changes outside the
repository are outside this summary.

An empty team opens guided onboarding automatically once the keystore is
unlocked. To add another agent later, run:
```text
/onboarding
```

`/onboarding` suggests an unused junior-developer persona from ten presets,
each with its own color and backstory. Use `/onboarding <name>` to prefill a
custom name. **Ctrl+P** goes back and **Ctrl+N** or **Enter** advances.
On the **Agent Color** step, use the arrow keys to browse named colors and Tab
to fine-tune RGB. Enter saves the agent. To configure an existing agent, run:
```text
/edit Rita
```

Type `/help` anytime inside the terminal to explore all commands, shortcuts, and capabilities.

Choose **Input Border** in `/settings` or run `/settings input_border <style>`
with `rounded`, `double`, `bold`, or `none`. Toggle the theme background with
**Input Highlight** or `/settings input_highlight yes|no`. The borderless
style keeps the highlight on.

Choose **User Message Highlight** or **Agent Response Highlight** in `/settings`.
Each has an **Off** option and an **RGB picker**. User messages can also use the
active theme. Open either picker directly with `/settings user_message_highlight_color` or `/settings agent_message_highlight_color`.

### Images and PDFs in chat

Use `&photo.jpg` or paste a workspace file path into chat. Paths with spaces can
be quoted, as in `&"my photo.jpg"`. After you send the prompt, each successfully
converted image or PDF shows as `[image pasted]`. Missing or unreadable files
keep their original text in the message.

### Credential storage

In `/settings`, choose **Credential Storage → Encrypted File** or run
`/settings use_os_keychain no` to use FedLite's password-protected keystore at
`~/.fedlite/keystore.enc.json`, even when the OS keychain is available.
Existing credentials stay in the backend where they were saved. Run
`/settings use_os_keychain yes` to use the OS keychain when available.
The iPhone/iSH build always uses the encrypted file.

### FedVoice

FedVoice is optional. Run `/voice` on a desktop build to see setup and playback
commands. For a LAN HTTP gateway, use `/voice server http://fedvoice:8080`.
For HTTPS, use the `https://` address and run `/voice cert /path/to/lan-cert.pem`
if the gateway uses its own certificate. Copy your account token to the clipboard
and run `/voice key` to save it in the keystore for that address.

Open an agent's settings with `/edit <agent>`. The Agent voice step controls
whether that agent speaks and which voice it uses. The same actions are
available with `/edit <agent> voice`. For example, `/edit Rita voice use
shared/Rita` assigns an existing voice and `/edit Rita voice yes` enables
playback. Install `ffplay` or `mpv` on the client for audio playback.
`/readback` plays the last completed response using the replying agent’s voice.
The response heading shows a spinner until the first speech samples arrive.

Automatic speech reads the reply directly by default. Use `/voice guidance yes`
to let the replying agent provide delivery directions based on its current
affect. FedLite uses directions only when the server is serving VoxCPM2 and
keeps the reply’s wording and punctuation. Qwen Base uses the assigned
reference voice with the original speech text.

Use `design <id> <directions>` or `reference <id> <wav-file>` in the voice
settings to make a draft. Use `preview` to hear it and `accept` to save it
to your private account and assign it to the agent. Finish editing to save
the agent's settings.

`/voice stt yes` enables microphone recording independently of playback.
Install `ffmpeg` for capture and hold **F12** or **Ctrl+R** to talk. Release
to put the transcript in the composer. `/voice send yes` sends on release.
The mic icon shows a level meter while listening, and the response heading
shows a spinner while transcription is pending.
`/voice hotword yes` enables Zipformer wakewords. `/mictest` shows signal
levels, detected text, and simulated chat actions. Use `/mictest stop` to
leave the test.

`/voice models` lists available server models. Choose a transcription model
with `/voice model <id>` or use `/voice transcribe <audio-file>` for a saved
recording. The server operator manages model downloads. iPhone/iSH omits FedVoice.

Desktop function keys mirror the main FEDERaiDE app. F1 opens Teams, F2
Sessions, F3 Settings, F4 the active agent's editor, and F5 the agent switcher.
F6 cycles views, F7 creates a folder, F8 changes the working directory,
F9 opens Run Settings, and F10 manages the Python virtual environment.

### Interface language

Use `/settings language bn` for Bengali, `/settings language hi` for Hindi, or
`/settings language en` for English. The setting takes effect immediately and
is saved for future sessions. Blank translations display the English text.

The embedded catalog lives in `internal/tui/ui_text.csv`. To add a language,
add a column named for its language code, enter its display name in the
`language_name` row, and add translated cells. Preserve format placeholders
such as `%s` and `%d`, and keep command and shortcut names executable.
Rebuild to pick up catalog edits.

### Themes

Run `/theme` and type to filter the list. Use the arrow keys to preview, Enter
to apply, and Esc to cancel. You can also apply a theme by name, for example
`/theme nord`. The built-in themes include the MIT-licensed
[Tinted Theming Base16 collection](https://github.com/tinted-theming/schemes/tree/6f92e2d42f1ecff784a7a7b2e1dc9da00a97b8b6/base16)
and work offline.

To add a custom theme, create `~/.fedlite/themes/my-theme.json` with these colors.
Use lowercase letters, numbers, hyphens, or underscores in the filename.

```json
{
  "background": "#191724",
  "foreground": "#e0def4",
  "accent": "#9ccfd8"
}
```

You can optionally set separate `primary` and `secondary` colors. Reopen
`/theme` or run `/theme my-theme` to load your file.

### Use a skill for one turn

To use a public GitHub skill repository, add it with
`/settings skill_repositories owner/repo`. You can enter several repositories
separated by commas. GitHub repository URLs also work.

Once configured, ask the agent to find a playbook by name or load one of its
Markdown references. The repository must contain `SKILL.md` files. Use
`/settings skill_repositories none` to remove all configured sources.
Upgrading clears every previously saved skill repository. Add the repositories
you want to use again with `/settings skill_repositories`.

### Team workspaces

The Default team opens `~/FedLiteDefaultWorkspace`. Switching teams opens
that team's own project folder. Team state and project files live in separate
directories. Existing files stay in place when upgrading, and an explicit
path such as `fedlite /path/to/project` still works at launch.

Open **Workspace Repo for this team** in Teams or run `/team workspace` to
configure a separate HTTPS remote, username, and PAT. If the remote already
contains a project, pull it into the workspace before starting work. Fedlite
creates local Git checkpoints after completed turns using an allowlist.
Use the workspace-specific **Pull**, **Push**, or **Sync** controls to
transfer changes. Team Git and `/rollback` apply to team state.

Run `/team workspace whitelist` to see the list or
`/team workspace whitelist .go .md Makefile go.mod` to replace it. Use
`/team workspace whitelist reset` to restore defaults. Registered secrets
are redacted in text snapshots and checked before pushes.

### Manage Git from the IDE

Press **Ctrl+G** in the IDE. In the file browser, the highlighted folder
sets the starting location. Git opens the containing worktree. The editor
and its execution view use the open file's folder.

Click a tab or use **Tab**, **← / →**, or **1–4** to switch between Changes,
History, Branches, and Remote. Changes opens with staged, unstaged, and
untracked files together. Use **V** to cycle through the staged and
unstaged filters. In the combined list, **S** stages and **U** unstages.

In History, **Enter** opens a commit's full diff. Merge commits are compared
with their first parent. Use **F** to choose an affected
file, **[** and **]** to move between files, and **0** to return to the full diff.

A conflicting merge opens a list of unresolved files. Press **Enter** on a
text file to edit it in the IDE. Save with **Ctrl+S**, return to the list with
**Ctrl+G**, and press **S** to stage the resolution. Open the conflict list
again with **M** from Changes. Once the conflicts are resolved, press **C**
in Changes to commit the merge.

Use Remote to configure an HTTPS origin and enter its username and PAT in a
masked form. Fedlite saves the credentials through the same keystore used for
team Git. Fetch updates local remote-tracking refs and tags. Pull fast-forwards
the current branch when possible, and Push asks for confirmation.

Use `/team git` or `/team relay` to open the masked credential form for team and
relay remotes. All three Git modes use HTTPS and pass credentials through the
same single-use askpass broker.

The Git view uses the \`git\` executable on \`PATH\`. If Git is unavailable,
including in an iSH installation without Git, the view reports that and leaves
the IDE available.

### Edit and run a file

Press **Ctrl+B** or use `/ide` to browse the workspace. Use
`/ide path/to/directory` to start in a directory or `/ide path/to/file.py` to
open or create a UTF-8 text file.
To open the IDE directly from your shell, run `fedlite --ide [path]` or
pass an existing file as `fedlite path/to/file.py`.

In the browser, **Enter** enters a directory or opens a file and closes the
browser. **Space** expands or collapses a folder in place. **→** expands a
folder or moves to its first child. **←** collapses a folder or moves to its
parent, and **Backspace** goes up a directory. **M** toggles a recursive mark.
You can unmark individual descendants. After opening a file, **Esc** returns
to the same browser listing with its marks and expanded folders. **Esc** in
the browser returns to chat.

**Ctrl+C** copies marked files with `--- relative/path ---` headers based on
the selection's common directory. PDFs, images, and other binary files contribute
only their headers. **Ctrl+F** forwards text and supported media to the active
agent. PDFs, images, and GIF frames use the same PNG attachment pipeline as
`&file`. With no marks, **Ctrl+F** forwards the highlighted item.

The editor shows line numbers and syntax highlighting. **Ctrl+O** opens a new
browser tab inside the IDE. **Ctrl+U** opens a blank file after you enter its
path. Press **Ctrl+S** to create it on disk. Click a filename in the tab strip or use
**Ctrl+P/N** to switch tabs. You can also
use `/ide path` from chat to open another file. Each text tab keeps its own
buffer and interactive shell. **Ctrl+B** switches between the IDE and chat,
including in Find and in the execution view.

- **Ctrl+S** saves. **Ctrl+R** saves and runs the file in an interactive shell
  in the file's directory. The shell stays open after the program exits.
- **Shift+Arrow** extends a selection. **Ctrl+A** selects the file.
  **Esc** clears a selection first. **Tab** or **Ctrl+]** indents selected lines,
  and **Shift+Tab** outdents them.
  Click to place the caret, drag to select, or **Shift+click** to extend the
  selection. Typing or pasting replaces the selection.
- **Ctrl+Z** undoes an edit. **Ctrl+Y** redoes it.
- **Ctrl+L** jumps to a line number. Enter confirms the jump and Esc cancels.
- **Ctrl+F** opens Find and Replace. **Tab** switches fields, and **Enter**
  adds a line to the active field. **Ctrl+F** or **Ctrl+N** finds the next
  match, **Ctrl+P** finds the previous one, and **Ctrl+R** replaces the match.
  **Ctrl+T** toggles Match Case and remembers the setting across restarts.
- **Ctrl+W** switches immediately between soft wrapping and hard wrapping and
  remembers the setting across restarts. Soft wrap reflows the display to fit
  the window. Hard wrap shows one row per file line and inserts a newline as
  you type past the wrap column. Pasting preserves the original line breaks.
- The mouse wheel scrolls vertically in the editor, browser, and execution
  view. **Ctrl+wheel** pans the editor horizontally in hard wrap mode.
- In the execution view, **Ctrl+A** interrupts the foreground program.
  Type `exit` to close the shell normally, or press **Ctrl+E** to stop the
  session. **Ctrl+T** switches between the editor and a live shell.
  Once the shell closes, **Esc** returns to the editor.

CSV files open in a read-only table. Use the arrow keys or mouse to move between
cells. **Shift+Arrows** or **Space** followed by arrows extends a rectangle.
**R** selects a row, **C** selects a column, **Ctrl+A** selects the table, and
**Ctrl+C** copies the current cell or selection. **B** toggles persistent
borders. **Esc** clears the selection before it closes the file.

When an agent shell command or file tool changes an open file, chat shows a
summary and the IDE opens the diff automatically. **Ctrl+D** hides or shows
the diff. It compares against the version from when the tab opened. CSV diffs
highlight added and removed columns and rows and show changed cell values side
by side. Each external change on a clean tab is a separate **Ctrl+Z** undo step.
**Ctrl+S** saves the version you restore. If a text tab has unsaved changes, the
editor keeps them and asks before replacing the changed version on disk. The iPhone/iSH IDE
keeps up to three tabs open and bounds file sizes, row counts, and PTY scrollback.

Run `/runsettings [language]` in chat to edit an executable and its flags
inline. The current values are prefilled. Flags can use `{file}` for the
source path, `{file_no_ext}` for that path without its extension, and
`{output}` for a temporary build output. Settings apply to future runs.

---

## Cross-build for Linux ARM

```bash
bash build.sh linux-arm64
bash build.sh linux-arm
```

These targets produce `build/fedlite-linux-arm64` and `build/fedlite-linux-arm`
(32-bit ARMv7) and are included in `bash build.sh all`. Both use pure Go
and can be cross-built without a C compiler.

## Cross-build for Android from Linux

Install Go 1.27.4 or newer and the [Android NDK](https://developer.android.com/ndk/downloads).
The release workflow uses NDK r27d (`27.3.13750724`).

```bash
export ANDROID_NDK_HOME=/path/to/android-ndk-r27d
bash build.sh android-arm64
bash build.sh android-arm
```

The outputs are `build/fedlite-android-arm64` and `build/fedlite-android-arm`
(32-bit ARMv7). Both use the Android system DNS resolver through CGO.
`bash build.sh all` builds both Android targets.

## Publishing a release

Update [VERSION](VERSION) to the next release tag, for example `v1.0.7`,
and push the change to `main`. GitHub Actions builds the nine binaries and
creates the matching Git tag and release for that commit. Release filenames
include the version, for example `fedlite-darwin-arm64-v1.0.7` for Apple
Silicon or `fedlite-v1.0.7.exe` for Windows. The installers still install
the command as `fedlite` (`fedlite.exe` on Windows).

The **Release & Publish** workflow can also be run manually for the version
in `VERSION`. Published versions are skipped.

## License

This project is licensed under the [GNU Affero General Public License v3.0](LICENSE).


### Active skills and team secrets

Use **/skills** to see the active agent's reusable tools and passive playbooks. In SEMI-AUTO or FULL-AUTO, an agent can stage workspace source files with prepare_active_skill, test the entry point, and register the tool and its manual with finalize_active_skill. Registered tools appear on the next turn. Use fix_active_skill to inspect, edit, test, or install dependencies, and manage_active_skill to rename or remove a tool.

Use **/secrets** to add a team mnemonic and value in the keyring. In a skill argument, write **%mnemonic%** to resolve the value locally. For source code and build commands, reference **FEDLITE_SECRET_NAME**, using the mnemonic in uppercase with hyphens replaced by underscores. The skill process receives only the environment secrets referenced by its package. The model receives redacted copies of outbound text, including prompts, skill descriptions, tool arguments and results, and online embedding inputs.

In the secrets panel, **Ctrl+D** deletes the selected entry and **Ctrl+P** purges the current team's entries. Press the same shortcut again to confirm.
