# FEDERaiDE

[![CI and release](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/actions/workflows/release.yml/badge.svg?branch=main&event=push)](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/actions/workflows/release.yml) [![Overall Go coverage](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/releases/latest/download/ci-go-statements.png)](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/actions/workflows/release.yml)

[![Latest release](https://img.shields.io/github/v/release/ROCK-LAB-PRIVATE-LIMITED/federaide?color=0969da)](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/releases/latest) [![Release downloads](https://img.shields.io/github/downloads/ROCK-LAB-PRIVATE-LIMITED/federaide/total?color=087c76)](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/releases) [![Last commit](https://img.shields.io/github/last-commit/ROCK-LAB-PRIVATE-LIMITED/federaide)](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/commits/main) [![Stars](https://img.shields.io/github/stars/ROCK-LAB-PRIVATE-LIMITED/federaide?style=flat)](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/stargazers) [![AGPL v3](https://img.shields.io/badge/license-AGPL--3.0-6d48a8)](LICENSE)

[![Linux · macOS · Windows · Termux · iSH](https://img.shields.io/badge/platforms-Linux%20%7C%20macOS%20%7C%20Windows%20%7C%20Termux%20%7C%20iSH-374151)](https://github.com/ROCK-LAB-PRIVATE-LIMITED/federaide/releases)

A terminal workspace for AI agents, team chats, code editing and automation. Run it on macOS, Linux, Windows, Android (Termux) or iOS (iSH).

## Quick Install

After running any of these commands, you can immediately launch `federaide` from anywhere.

### Linux / macOS / Android (Termux) / iOS (iSH)

The installer uses curl or wget and detects Omarchy automatically. On Omarchy it asks whether to make FEDERaiDE the default assistant. Press Enter to keep your current assistant. To install only the CLI there, use [install-curl.sh](install-curl.sh) directly.

```sh
sh -c 'u=https://raw.githubusercontent.com/ROCK-LAB-PRIVATE-LIMITED/federaide/main/install.sh; if command -v curl >/dev/null; then s=$(curl -fsSL "$u"); elif command -v wget >/dev/null; then s=$(wget -qO- "$u"); else echo "Install curl or wget first" >&2; exit 1; fi && exec sh -c "$s"'
```

---

### Windows (PowerShell)

Open PowerShell and run:
```powershell
irm https://raw.githubusercontent.com/ROCK-LAB-PRIVATE-LIMITED/federaide/main/install-windows.ps1 | iex
```

---

## Getting Started

Once installed, simply start the harness:

```bash
federaide
```

On iOS (iSH), full-screen background painting is off by default to keep the terminal responsive.
Use `/themebg on` or `/themebg off` in chat, or `/themebg` to toggle it.
The change takes effect immediately and persists across sessions.

**Ctrl+Q** quits from any screen. In chat, **Ctrl+A** cancels the active prompt
or clears an unsent draft, and **Ctrl+C** copies the last agent reply.
**Esc** jumps to the latest message in the desktop and Termux chat viewport.

With `/settings interrupt_mode steer` (the default), a plain message goes to
the selected agent. Use an explicit mention to steer someone else. A running
agent receives it at the next tool or response boundary. A scheduled agent
receives it on their next turn. If the recipient has no turn left, they get
one at the end of the queue.

A spinner occupies the message’s timestamp slot until all recipients have
received it. The footer shows what is waiting. In chat, **Ctrl+S** cancels
the current workflow and sends outstanding messages immediately, preserving
your unsent draft. Recipients who already received a message won't get it twice.

Use `/settings interrupt_mode immediate` to interrupt on submission. Both hard
interrupts work like **Ctrl+A** followed by a new prompt. They stop the active
batch, including parallel agents and background terminal jobs, and clear the
old handoff queue. Completed actions stay in effect.

Run `federaide -rec` to record from launch until you quit. With asciinema
installed, FEDERaiDE saves `footage.cast` in the startup workspace and uses
`footage1.cast`, `footage2.cast`, and so on when the earlier names are taken.
Without asciinema, FEDERaiDE starts normally.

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

### Word, Excel and PowerPoint files

Attach a workspace file with `&proposal.docx`, `&sales.xlsx` or `&briefing.pptx` for a text preview. Agents can use `read` to inspect specific paragraphs, rows, sheets or slides. The built-in tools run locally in pure Go without Microsoft Office or a Python installation.

| Tool | Example request |
| --- | --- |
| `docx` | Create a project brief with headings and a milestones table. Replace the project name throughout the document body. |
| `xlsx` | Write monthly sales to a new sheet, format the header, add a total formula and chart the figures. |
| `pptx` | Make a three-slide briefing, add a PNG and speaker notes, then move the summary slide to the front. |

After a save, the agent reopens the output and receives a structural preview. It can check Word paragraph alignment and captions, Excel formulas, direct cell styles and chart anchors, and PowerPoint shape positions and sizes. These checks cannot confirm exact page layout or text wrapping. Use `feedback: false` to skip readback on intermediate saves.

Office previews show the first and last 20 lines by default. Adjust this with `/settings tool_output_context_lines <lines>`. For omitted content, use `read` with `start_line` and `end_line` for Word paragraphs or Excel rows, and `start_page` and `end_page` for sheets or slides. Ranges are one-based and inspect the current file.

Each tool checks write permissions. Creation requires a new path. Edits update the original unless you ask for a copy with a new `output_path`. A failed operation cancels the whole batch. For complex templates, edit a copy and check the layout in your Office viewer. Word replacements cover body paragraphs and table cells. Spreadsheet formulas are saved for the viewer to calculate.

On iPhone, iSH runs one Office worker at a time. File size is limited to 8 MiB, expanded input to 20 MiB and each worker request to 512 KiB. Large images, complex XML and sparse worksheets have additional memory guards. Split large requests into smaller edits.

Excel supports pivot tables, conditional formatting, dropdown lists, frozen panes, sparklines and column, bar, line, pie, area, doughnut and scatter charts. PowerPoint supports layout selection, theme fonts and accent colour, geometric shapes, image or solid backgrounds, transitions and click-to-appear or fade entrances on slides without existing animation timing.

#### Editing Word documents

Use `read` first. It numbers paragraphs in document order, including pictures, captions and table cells. To center an existing picture in paragraph 7 and add a visible caption, pass this request to `docx`.

```json
{
  "action": "edit",
  "path": "report.docx",
  "output_path": "review.docx",
  "operations": [
    {"op": "format_image", "paragraph": 7, "align": "center", "wrap": "inline",
     "caption": "Survey area", "numbered": true}
  ]
}
```

Use one picture per target paragraph. For several pictures, edit from the highest paragraph number down because inserting a caption shifts subsequent paragraphs. A new caption follows the picture. Editing it again updates the adjacent Caption paragraph. Complex captions with bookmarks or links require separate editing. Use `text` for alternative text. Specify just `width` or `height` in points to preserve proportions. Floating pictures support `square`, `tight` and `top_bottom` wrapping.

Read the saved file and check both the image alignment and the following caption. The preview reports direct formatting and samples the first run of each paragraph. Check inherited styles and pagination in Word and refresh fields for final figure numbers, page numbers and the table of contents.

| Operation | Options |
| --- | --- |
| `format` | Target a paragraph by number. Set alignment, font, point size, color, highlight, shading, emphasis, line spacing, space before and after, or first-line indent. Negative indent gives a hanging indent. |
| `format_table` | Target a cell paragraph. Set column widths in points, borders, fill, vertical alignment and cell text formatting. |
| `paragraph`, `heading`, `bullet`, `number`, `table`, `image`, `hyperlink`, `page_break`, `toc` | Append or insert using `before` or `after` with a paragraph number. List levels run from 0 to 8. |
| `page`, `margins`, `header`, `footer` | Set final-section paper size, orientation, margins in points and default header or footer text with optional `page_number`. |

For text and tables, `style_id` references an existing paragraph or table style. Use `run_style` for a character style. The `effects` array supports bold, italic, underline, strike, double_strike, caps, small_caps, outline, shadow, emboss, imprint, hidden, no_proof and snap_to_grid. A leading minus disables an effect, for example `["-bold", "small_caps"]`.

### Search for images

Ask a vision-enabled agent to “Find five photos of orcas, save them to photos/ and use the best one on the title slide.” The `search_web_images` tool searches Openverse by default and returns previews, source links, creator and licence metadata. Check the source terms before publishing. The tool follows the same permission rules as other file-writing tools.

Use `/limits image_results 3` to request three results by default or `/limits image_results reset` to restore five. A call can ask for fewer. The attachment pipeline caps each search at six images on iSH or twenty elsewhere. Some results may be unavailable. Without `download_dir`, previews stay in the attachment cache. With it, the tool saves normalized PNGs in the workspace and reports any fallback to a thumbnail. Existing files are never overwritten.

For Google Images, use a trusted [SearXNG instance](https://docs.searxng.org/dev/search_api.html) with JSON search and the Google Images engine enabled. The instance receives your query. Google results may be copyrighted. Check permission and licence terms at the original source before reusing any image.

```text
/settings searxng_url https://search.example.org
/settings image_search_provider google
```

Replace the example URL with your instance URL. Use `/settings image_search_provider openverse` to switch back. The image provider is independent of the web search provider. Both share the SearXNG URL when using SearXNG.

### Images and PDFs in chat

Use `&photo.jpg` or paste a workspace file path into chat. Paths with spaces can
be quoted, as in `&"my photo.jpg"`. After you send the prompt, each successfully
converted image or PDF shows as `[image pasted]`. Missing or unreadable files
keep their original text in the message.

### Credential storage

In `/settings`, choose **Credential Storage → Encrypted File** or run
`/settings use_os_keychain no` to use FEDERaiDE's password-protected keystore at
`~/.federaide/core/keystore.enc.json`, even when the OS keychain is available.
Existing credentials stay in the backend where they were saved. Run
`/settings use_os_keychain yes` to use the OS keychain when available.
The iPhone/iSH build always uses the encrypted file.

FEDERaiDE stores agent tool permissions in the local keyring, scoped to the
team. On the first unlocked load, it imports existing tool settings and
removes them from the agent profile files. Teams can still sync profiles
through Git. Each device manages its own tool permissions, and an agent
restored without a local policy starts with tools disabled.

### VoxFederaide

VoxFederaide is optional. Run `/voice` on a desktop build to see setup and playback
commands. For a LAN HTTP gateway, use `/voice server http://voxfederaide:8090`.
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
affect. FEDERaiDE uses directions only when the server is serving VoxCPM2 and
keeps the reply’s wording and punctuation. Qwen Base uses the assigned
reference voice with the original speech text.

Use `design <id> <directions>` or `reference <id> <wav-file>` in the voice
settings to make a draft. Use `preview` to hear it and `accept` to save it
to your private account and assign it to the agent. Finish editing to save
the agent's settings.

`/voice stt yes` enables microphone recording independently of playback.
FEDERaiDE can use Windows audio for capture and playback. On macOS and Linux,
install `ffmpeg` for capture and `ffplay` or `mpv` for playback. Hold **F12**
or **Ctrl+R** to talk. Release
to put the transcript in the composer. `/voice send yes` sends on release.
The mic icon shows a level meter while listening, and the response heading
shows a spinner while transcription is pending.
`/voice hotword yes` enables Zipformer wakewords. In hotword mode, press
**F12** or **Ctrl+R** to mute or resume the microphone. The footer shows
🎙️× when it’s muted. `/mictest` shows signal
levels, detected text, and simulated chat actions. Use `/mictest stop` to
leave the test.

`/voice models` lists available server models. Choose a transcription model
with `/voice model <id>` or use `/voice transcribe <audio-file>` for a saved
recording. The server operator manages model downloads. iPhone/iSH omits VoxFederaide.

For ElevenLabs, copy the API key to the clipboard and run
`/voice elevenlabs-key` by itself. The team key works for playback and dictation.
Use `/edit <agent> voice provider elevenlabs` and `/edit <agent> voice yes`
to enable playback for an agent. Select dictation with
`/voice stt-provider elevenlabs` and `/voice stt yes`. ElevenLabs dictation
uses push-to-talk. `/voice` shows the dictation provider and the active
agent’s playback provider. `/mictest` lets you check the local microphone.

Desktop function keys mirror the main FEDERaiDE app. F1 opens Teams, F2
Sessions, F3 Settings, F4 the active agent's editor, and F5 the agent switcher.
F6 cycles views, F7 creates a folder, F8 changes the working directory,
F9 opens Run Settings, and F10 manages the Python virtual environment.

### Add MCP servers

Open `/mcp setup`, or press **Ctrl+N** in `/mcp`. Paste the named JSON
snippet from the server’s docs and press **Ctrl+S** to validate it locally.
Review the new entries, then press **Ctrl+R** to merge them into the current
team’s configuration and refresh. An existing server with the same name is
left intact.

For plain installation notes, press **Ctrl+G** to draft entries using your
configured model. This sends only the notes in the setup editor. Keep secrets
out of those notes. Edit the draft locally with **Ctrl+E**, then review again
before connecting. Only run local commands and connect to endpoints you trust.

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

To add a custom theme, create `~/.federaide/core/themes/my-theme.json` with these colors.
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
Configured sources survive normal updates. Older lists without the current
opt-in marker are cleared during migration. Re-add trusted sources with
`/settings skill_repositories` if needed. This only changes the source list.

### Team workspaces

The Default team opens `~/FEDERaiDEDefaultWorkspace`. Switching teams opens
that team's own project folder. Team state and project files live in separate
directories. Existing files stay in place when upgrading, and an explicit
path such as `federaide /path/to/project` still works at launch.

### Open the IDE from a terminal

Run `federaide ide` to browse the current directory. Normal installs and
`/update` add an `ide` shortcut when the name is available. When upgrading
from an older version, launch `federaide` once to enable the shortcut.

```sh
ide ./src                # Open the folder tree
ide "project notes.md"   # Edit a file or start a named draft
federaide ide main.go    # Same command without the shortcut
```

The agent workspace follows the folder you open or the parent directory of a file or draft. An explicit `--workspace` takes precedence. Relative paths start at the directory where you ran the command. Press
Ctrl+S to write a new file. Opening a draft alone leaves the disk untouched.
Use `federaide ./ide` to launch a workspace literally named `ide`.

Open **Workspace Repo for this team** in Teams or run `/team workspace` to
configure a separate HTTPS remote, username, and PAT. If the remote already
contains a project, pull it into the workspace before starting work. FEDERaiDE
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
masked form. FEDERaiDE saves the credentials through the same keystore used for
team Git. Fetch updates local remote-tracking refs and tags. Pull fast-forwards
the current branch when possible, and Push asks for confirmation.

Use `/team git` for team Git credentials. All three Git modes use HTTPS and pass credentials through the same single-use askpass broker.

### Create a team

Run `/team create` or press **N** in `/team`. Enter the display name and accept
the suggested team folder or enter a path. The optional identity statement
becomes the team's `README.md`. Leave it blank to preserve an existing README.

The team and workspace each have a separate optional HTTPS Git remote.
Leave a URL blank to skip that repository's username and PAT. Both fields
default to blank. Team sync needs a PAT, which you can add later with
`/team git`. Use `/team workspace` for workspace credentials. At review, press
Enter to create a local team. With a team remote, use ↑/↓ to choose
**Save Team** (the default) or **Restore**. Restore loads the existing team
into a new or empty folder, keeps its README and opens its agents and chats.
The direct command `/team create <name> [folder]` is still available.

Team Git tries to merge remote changes automatically on pull, sync, and
push when the remote is ahead. If edits conflict, Git aborts the attempted
merge and opens a conflict dialog with no default selection. Use ↑/↓ to
choose **Keep Local** to replace the remote branch or **Keep Remote** to reset
local team files. Press Enter to review, then **Y** to confirm. **N** or **Esc**
returns to the choices. The dialog requires a decision to continue in chat.
**Ctrl+Q** still quits the application. If either revision changes, run `/team sync` to review the new state.
A conflict from startup or background sync waits until chat is available.

### Set up a relay

Switch to the team you want to connect. Run `/team relay` or press **R** in `/team` to configure the active team. Enter the HTTPS repository URL, optional username, personal access token (PAT), and channel pre-shared key (PSK). Leave the PAT blank to reuse a saved token for that same repository. To join a channel, enter the PSK shared by the trusted team. Leaving it blank keeps the current key or generates one if needed.

Both secret fields are masked. Use Ctrl+U to clear a field. In either setup, Enter advances, Ctrl+B or Shift+Tab goes back, and Esc cancels. Confirm the relay review with Enter to save and publish the active team's manifest. Press **P** in `/team` or run `/team peers` to refresh the active team’s peer list. Highlight a team and press Enter to edit its incoming dispatch permissions. Space toggles tools, memory, or affect. Press Ctrl+S and enter your master password to save, or Esc to return without saving. `/dispatch_permissions` opens the same editor using the local roster.

Run `/team psk` without arguments to replace the active team's key locally. Enter it only in the masked field and confirm the team. Federaide does not display saved or generated keys. For multiple peers, generate a strong random key in a password manager and enter the same key on each peer. Rotate any key previously displayed or entered inline.

Teams that share a relay pre-shared key (PSK) form one trust domain.
Use `/dispatch_permissions` to limit the tools, memory and affect available
to incoming tasks from each team. By default, approved incoming dispatches
use persistent memory with tools and affect disabled. Turn off memory for
a peer to use NoMem. These settings help prevent mistakes and
limit what a peer agent can do. Anyone who holds the PSK can act as another
team in that group. Keep mutually untrusted teams on separate keys and relays.

A relay access token (PAT) controls repository access. It does not grant the
PSK. If a device or relay credential is compromised, revoke the affected
PAT and rotate any exposed PSK. After peers publish their new identities,
review and approve incoming permissions again. A new public key gets a new
permission record. Restoring an old key can restore its previous grants.

Each device records received message IDs locally for each sender and recipient.
A repeated ID cannot start a second task while its receipt remains on that
device. A fresh installation has no receipt history. Dispatch attachments
must be inside the workspace. A bundle can contain up to 4,096 archive entries
and 256 MiB of uncompressed data.

The Git view uses the \`git\` executable on \`PATH\`. If Git is unavailable,
including in an iSH installation without Git, the view reports that and leaves
the IDE available.

### Edit and run a file

Press **Ctrl+B** or use `/ide` to browse the workspace. Use
`/ide path/to/directory` to start in a directory or `/ide path/to/file.py` to
open or create a UTF-8 text file.
To open the IDE directly from your shell, run `federaide --ide [path]` or
pass an existing file as `federaide path/to/file.py`.

In the browser, **Enter** enters a directory or opens a file and closes the
browser. **Space** expands or collapses a folder in place. **→** expands a
folder or moves to its first child. **←** collapses a folder or moves to its
parent, and **Backspace** goes up a directory. **M** toggles a recursive mark.
You can unmark individual descendants. After opening a file, **Esc** returns
to the same browser listing with its marks and expanded folders. **Esc** in
the browser returns to chat.

**Ctrl+C** copies marked files with `--- relative/path ---` headers based on
the selection's common directory. PDFs, images, and other binary files contribute
only their headers. Outside iOS, copying has no app-defined size limit. Available
memory and the system clipboard can still limit large copies.
**Ctrl+F** forwards text and supported media to the active agent, with a 2 MiB
text budget including headers. On iOS, both operations have a 256 KiB budget
and inspect up to 4,096 entries. PDFs, images, and GIF frames use the same PNG attachment pipeline as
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
editor keeps them and asks before replacing the changed version on disk.

### Adjust IDE limits

Run `/limits` in chat to see the available settings. `/limits file` shows the
current file limit and the platform default. For example, `/limits file 16MiB`
allows files up to 16 MiB. Sizes accept KiB, MiB, or GiB. Bare sizes use KiB.
Use whole numbers for counts.

- `/limits lines unlimited` removes the line cap. A value of `0` also removes a cap.
- `/limits file reset` restores just the file size default.
- `/limits reset` restores all IDE defaults for this installation.

| Setting | Terminal including Termux | iPhone / iSH |
| --- | ---: | ---: |
| `file` | 4 MiB | 512 KiB |
| `lines` | Unlimited | 8,192 |
| `tabs` | 8 | 3 |
| `undo` | 256 | 256 |
| `csv_rows` | 65,536 | 8,192 |
| `csv_cells` | 250,000 | 24,000 |
| `csv_undo` | 32 | 32 |
| `folder_entries`, `selection_entries` | Unlimited | 4,096 |
| `copy` | Unlimited | 256 KiB |
| `forward` | 2 MiB | 256 KiB |
| `terminal_rows` | 512 | 128 |
| `terminal_columns` | 2,048 | 1,024 |
| `terminal_paste` | 64 KiB | 64 KiB |
| `input_chars` | 4,096 | 4,096 |

Settings persist across launches. Reopen an existing buffer or start a new IDE
terminal to pick up its new size. Text undo history also uses the file size as
a byte budget. CSV history and multi-cell copies use up to twice that size.
Copy and forward apply to marked files. Model context limits still apply.
Large files or long histories can exhaust memory, especially on iSH.

Run `/runsettings [language]` in chat to edit an executable and its flags
inline. The current values are prefilled. Flags can use `{file}` for the
source path, `{file_no_ext}` for that path without its extension, and
`{output}` for a temporary build output. Settings apply to future runs.

---

### Active skills and team secrets

Use **/skills** to see the active agent's reusable tools and passive playbooks. In SEMI-AUTO or FULL-AUTO, an agent can stage workspace source files with prepare_active_skill, test the entry point, and register the tool and its manual with finalize_active_skill. Registered tools appear on the next turn. Use fix_active_skill to inspect, edit, test, or install dependencies, and manage_active_skill to rename or remove a tool.

Use **/secrets** to add a team mnemonic and value in the keyring. In a skill argument, write **%mnemonic%** to resolve the value locally. For source code and build commands, reference **FEDLITE_SECRET_NAME**, using the mnemonic in uppercase with hyphens replaced by underscores. The skill process receives only the environment secrets referenced by its package. The model receives redacted copies of outbound text, including prompts, skill descriptions, tool arguments and results, and online embedding inputs.

In the secrets panel, **Ctrl+D** deletes the selected entry and **Ctrl+P** purges the current team's entries. Press the same shortcut again to confirm.

### Terminal Output

Agents see the first and last 20 lines of long terminal results by default. Change the preview size with `/settings tool_output_context_lines <lines>`. To read more, the agent calls the same terminal tool with the preview's `output_id`. Set `from` to `head` or `tail` and use `offset` for the total number of lines to return from that end. For example, `from: "head", offset: 80` returns the first 80 lines, or the entire result if it is shorter.

The default text `read` and terminal tool preview show the first and last 20 lines. Change the preview count in settings, or request a specific text range with `start_line` and `end_line`. The text reader rejects unsupported binary data. Agent terminals drain binary output without displaying it and retain a bounded transcript so large streams cannot keep growing in memory.

### Contractors

Open `/contractors` and choose **Add contractor** to configure a harness, or run `/contractors edit <name>` to edit one. Choose **Delete contractor** or run `/contractors delete <name>` to review a removal. When adding or editing, choose a preset, confirm its executable and arguments, and review the folder and timeout. **Test and save** runs a short task and checks for the expected reply before saving. Each name creates a separate tool, such as `contractor_codex` or `contractor_claude`. Enable the named tool for a foreground agent in its tools picker. For scheduled runs, select the profile in the schedule’s tools picker and save its approved task prompt or explicitly permit the agent to choose the prompt with `{"allow_dynamic_prompt":true}`. For incoming dispatches, give the profile an absolute folder and grant it to the sending team in `/dispatch_permissions`. Changing a profile or an approved background folder requires fresh approval.

For a local smoke test on macOS or Linux, choose **Custom executable · plain text**. Name the profile `smoke`, set the executable to `/usr/bin/printf`, and add two arguments separately, `%s\n` and `{prompt}`. Accept the defaults and choose **Test and save**. Then enable `smoke` in the foreground agent’s tools picker (Ctrl+O) and ask the agent to call `contractor_smoke` with action `start` and prompt `hello`. The tool result should contain `hello`. Repeat with action `background` to check the callback. Choose the **Codex · interactive approvals** preset to test a real Codex installation instead.

Choose **Claude Code CLI · interactive stream** for the installed `claude` command or **Hermes Agent · interactive ACP** for `hermes acp`. These presets pass supported permission requests through the harness stream. Claude Code also surfaces `AskUserQuestion`, and Codex App Server surfaces supported questions and MCP forms. The Claude Agent SDK profile remains available for custom integrations. The headless Codex, Claude, and Hermes presets read one-shot outputs, and plain-text wrappers can report blocked approvals with the configured `permission_exit_code`.

A custom bridge can use newline-delimited JSON in `protocol` format. FEDERaiDE sends `{"type":"task","prompt":"…"}`. A bridge can emit `{"type":"request","id":"q1","kind":"input","prompt":"…","secret":false}` or an `approval` request using the same fields. FEDERaiDE sends a `reply` with the request ID and an `input` or `approve` field. A bridge finishes with a `result`, `error`, or `permission_unavailable` event. For a direct CLI job that reports `can_input`, the agent reads the output before deciding how to respond. In foreground YOLO, it can call `approve` to send the configured approval line, or `input` with no request ID to send a line. It can call `ask_user` with a prompt and no request ID to show the same input card used for terminals. FEDERaiDE does not infer approvals from console text. The default reply is `y` followed by Return for approval, and `n` followed by Return for denial. Set **Custom approval reply** or **Custom denial reply** to override either line. For direct CLIs, pass the task as a standalone `{prompt}` argument so stdin stays available for the reply. Programs that accept tasks on stdin and read to EOF retain their one-shot behavior. JSON wrappers with an explicit custom reply can also receive the task as the first line on stdin.

Completed and interrupted Codex App Server and Claude Code CLI jobs can return a `resume_ref`. Give that reference to an agent in a later FEDERaiDE chat, or ask it to look up recent threads with the contractor’s `threads` action. The continuation uses the same harness session and original folder. To remove a tracked reference, ask the agent to forget that saved session and confirm the request. The harness session stays intact. Any scheduled resume using that reference will fail. FEDERaiDE stores the reference in the keystore under the originating team and agent. A provider usage limit reports `rate_limited`, preserves partial output, and includes a reset time if the provider reports one. The same head-and-tail setting applies to task output and diagnostics.

To schedule a continuation, ask the agent in Safe or Semi-Auto to propose a one-time resume with the reference and a local start time, then review the pinned contractor and folder and approve with your keyring password. If the provider is still at its limit, the resumed run reports the limit again. FEDERaiDE agents treat contractor-created results and files as read-only unless you explicitly authorize edits.

Use `wait` or `resume` with the job ID to rejoin a running job. Use `resume` with a new prompt after completion to continue the harness conversation in the original FEDERaiDE chat with Codex App Server, Claude Code CLI, or an ACP harness that supports loading sessions. Codex App Server also supports live `interject`. Use it when the user explicitly wants to redirect an active turn. A `background` run returns a job ID immediately and queues requests and completion in the originating chat. Use `output` with the job ID and the returned page offset to read more from the selected end.

The default profile asks on wait outside YOLO. In foreground YOLO, the agent receives the approval request first and can call `approve` with the request ID to send the native response. **Let the agent bring the request to the user** and **Stop the job on a permission request** override that default. Scheduled jobs and incoming dispatches keep their existing approval policy. Questions that require a human answer and secrets still go to the user. Use Ctrl+E to expand approval details with the default view. One decision covers the complete request.

The folder supplies the child process’s starting directory. The contractor’s own sandbox, tools, and permissions determine what it can access. Install harness executables, wrappers, configuration files, and SDK dependencies in trusted locations before granting a profile to a scheduler or team.

### Storage and upgrades

New terminal and Android installations use `~/.federaide/core` for app data, `~/.federaide/core/teams/default` for the default team and `~/FederaideDefaultWorkspace` for its files. Other teams have their own workspaces. Desktop stores its sandbox data separately.

If you already use FedLite, leave `~/.fedlite` and your `FedLite…Workspace` folders in place. FEDERaiDE continues using them so saved paths, credentials, permissions and chat history still work. When supported, it creates shortcuts (symbolic links) under the new names as you open teams. They point to the same files. If both names already exist, the original FedLite location takes precedence and the directories stay separate.

### Teams from the Python version

When FEDERaiDE starts, it checks the Python registry in `~/.federaide/global_settings.json` (with an older fallback in `~/.federate`) and the default `~/.federate` team. Each accessible team with valid agent profiles gets a separate copy under `~/.federaide/core/teams`. The original files and your active team stay in place.

Open `/team` and select a team such as `Studio_legacy`. If that name or workspace is taken, look for `Studio_2_legacy`. Use `/team rename Studio` to rename the selected team. Renaming or removing a copy persists across restarts.

The copy includes the team theme, default agent and compatible agent profiles, including backstories, models and provider URLs. Check the URLs, reconnect credentials and review tool permissions before use. Tools start disabled. Chat history, memory, skills, schedules, Git connections and workspace files stay in the Python installation.

## Cross-build for Linux ARM

```bash
bash build.sh linux-arm64
bash build.sh linux-arm
```

These targets produce `build/federaide-linux-arm64` and `build/federaide-linux-arm`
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

The outputs are `build/federaide-android-arm64` and `build/federaide-android-arm`
(32-bit ARMv7). Both use the Android system DNS resolver through CGO.
`bash build.sh all` builds both Android targets.

## Publishing a release

Update [VERSION](VERSION) to the next release tag, for example `v3.0.0`,
and merge the change through `dev` into `main`. GitHub Actions builds the nine binaries and
creates the matching Git tag and release for that commit. Release filenames
include the version, for example `federaide-darwin-arm64-v3.0.0` for Apple
Silicon or `federaide-v3.0.0.exe` for Windows. The installers install
the command as `federaide` (`federaide.exe` on Windows).

The **Release & Publish** workflow can also be run manually for the version
in `VERSION`. Published versions are skipped.

## License

This project is licensed under the [GNU Affero General Public License v3.0](LICENSE).
