package tui

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/tools"
)

type ideBrowserEntry struct {
	name, path string
	fileGlyph  string
	directory  bool
	parent     bool
	depth      int
	expanded   bool
	treePrefix string
	lastChild  bool
}

const (
	ideBrowserCursorWidth = 2
	ideBrowserBranchWidth = 2
	ideBrowserLevelWidth  = ideBrowserBranchWidth + ideBrowserCursorWidth
)

type ideDirectory struct {
	path    string
	entries []ideBrowserEntry
	limited bool
}

type ideBrowser struct {
	dir         *ideDirectory
	cursor, top int
	marks       map[string]bool
}

type ideBrowserExpandMsg struct {
	screen *ideScreen
	index  int
	dir    *ideDirectory
	err    error
}

type ideBrowserActionMsg struct {
	screen  *ideScreen
	message string
	forward bool
	err     error
}

func readIDEDirectory(ctx context.Context, path string, lowMem bool) (*ideDirectory, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	dir := &ideDirectory{path: path}
	limit := editorLimitFor(config.EditorEntries, lowMem)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(128)
		for _, entry := range entries {
			if len(dir.entries) >= limit {
				dir.limited = true
				break
			}
			path := filepath.Join(path, entry.Name())
			isDirectory := entry.IsDir()
			var info os.FileInfo
			if entry.Type()&os.ModeSymlink != 0 {
				info, _ = os.Stat(path)
				isDirectory = info != nil && info.IsDir()
			}
			var glyph string
			if !isDirectory {
				glyph = ideFileIcon(entry.Name())
				if glyph == "" {
					if info == nil && entry.Type().IsRegular() {
						info, _ = entry.Info()
					}
					switch {
					case info != nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0:
						glyph = "\ueae8"
					case entry.Type()&os.ModeSymlink != 0:
						glyph = "\uf481"
					default:
						glyph = "\uf15b"
					}
				}
			}
			dir.entries = append(dir.entries, ideBrowserEntry{name: entry.Name(), path: path, directory: isDirectory, fileGlyph: glyph})
		}
		if lowMem {
			runtime.Gosched()
		}
		if err == io.EOF || dir.limited {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(dir.entries, func(i, j int) bool {
		a, b := dir.entries[i], dir.entries[j]
		if a.directory != b.directory {
			return a.directory
		}
		return a.name < b.name
	})
	if len(dir.entries) > 0 {
		dir.entries[len(dir.entries)-1].lastChild = true
	}
	if parent := filepath.Dir(path); parent != path {
		dir.entries = slices.Insert(dir.entries, 0, ideBrowserEntry{name: "..", path: parent, directory: true, parent: true})
	}
	return dir, nil
}

func (dir *ideDirectory) foldersOnly(root bool) {
	dir.entries = slices.DeleteFunc(dir.entries, func(e ideBrowserEntry) bool { return !e.directory })
	if len(dir.entries) > 0 {
		dir.entries[len(dir.entries)-1].lastChild = true
	}
	if root {
		index := 0
		if len(dir.entries) > 0 && dir.entries[0].parent {
			index = 1
		}
		dir.entries = slices.Insert(dir.entries, index, ideBrowserEntry{name: ".", path: dir.path, directory: true, lastChild: index == len(dir.entries)})
	}
}

func (b *ideBrowser) setDirectory(dir *ideDirectory) {
	var previous string
	if b.dir != nil {
		previous = b.dir.path
	}
	b.dir = dir
	b.cursor, b.top = 0, 0
	if len(dir.entries) > 1 && dir.entries[0].parent {
		b.cursor = 1
	}
	for i, entry := range dir.entries {
		if entry.path == previous && !entry.parent {
			b.cursor = i
			break
		}
	}
}

func ideMarked(marks map[string]bool, path string) bool {
	for {
		if marked, ok := marks[path]; ok {
			return marked
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

func (b *ideBrowser) toggleMark(path string) {
	mark := !ideMarked(b.marks, path)
	for candidate := range b.marks {
		rel, err := filepath.Rel(path, candidate)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			delete(b.marks, candidate)
		}
	}
	if parent := filepath.Dir(path); parent == path || ideMarked(b.marks, parent) != mark {
		b.marks[path] = mark
	}
}

func (m *Model) handleIDEBrowserKey(key tea.KeyMsg) tea.Cmd {
	s := m.ide
	b := s.browser
	entries := b.dir.entries
	switch key.String() {
	case "left":
		if b.cursor < len(entries) {
			entry := entries[b.cursor]
			if entry.expanded {
				b.collapse()
				return nil
			}
			if entry.depth > 0 {
				for i := b.cursor - 1; i >= 0; i-- {
					if entries[i].depth < entry.depth {
						b.cursor = i
						return nil
					}
				}
			}
		}
		fallthrough
	case "backspace":
		if parent := filepath.Dir(b.dir.path); parent != b.dir.path {
			return m.loadIDEFile(parent)
		}
	case "up":
		b.cursor = max(0, b.cursor-1)
	case "down":
		b.cursor = min(max(0, len(entries)-1), b.cursor+1)
	case "pgup":
		b.cursor = max(0, b.cursor-max(1, m.ideBodyRows(m.ideViewHeight())-1))
	case "pgdown":
		b.cursor = min(max(0, len(entries)-1), b.cursor+max(1, m.ideBodyRows(m.ideViewHeight())-1))
	case "home":
		b.cursor = 0
	case "end":
		b.cursor = max(0, len(entries)-1)
	case "enter":
		if b.cursor < len(entries) {
			return m.loadIDEFile(entries[b.cursor].path)
		}
	case "right", " ":
		if b.cursor < len(entries) {
			entry := entries[b.cursor]
			if entry.directory && !entry.parent {
				if !entry.expanded {
					return m.expandIDEFolder(entry.path, b.cursor)
				}
				if key.Type == tea.KeyRight {
					if b.cursor+1 < len(entries) && entries[b.cursor+1].depth > entry.depth {
						b.cursor++
					}
				} else {
					b.collapse()
				}
			}
		}
	case "m", "M":
		if b.cursor < len(entries) && !entries[b.cursor].parent {
			b.toggleMark(entries[b.cursor].path)
		}
	case "i", "I":
		m.idePreferences.NerdIcons = !m.idePreferences.NerdIcons
		return m.saveIDEPreferences()
	case "ctrl+c":
		return m.useIDEBrowserSelection(false)
	case "ctrl+f":
		return m.useIDEBrowserSelection(true)
	}
	return nil
}

func (b *ideBrowser) collapse() {
	entries := b.dir.entries
	entry := &entries[b.cursor]
	end := b.cursor + 1
	for end < len(entries) && entries[end].depth > entry.depth {
		end++
	}
	entry.expanded = false
	b.dir.entries = slices.Delete(entries, b.cursor+1, end)
}

func (m *Model) expandIDEFolder(path string, index int) tea.Cmd {
	screen := m.ide
	lowMem := iphoneMode.Load()
	if len(screen.browser.dir.entries) >= editorLimit(config.EditorEntries) {
		screen.message = uiText("collapse_a_folder_to_expand")
		return nil
	}
	screen.pending, screen.message = true, uiText("expanding_folder")
	return func() tea.Msg {
		dir, err := readIDEDirectory(screen.ctx, path, lowMem)
		return ideBrowserExpandMsg{screen: screen, dir: dir, index: index, err: err}
	}
}

func (m *Model) finishIDEFolderExpansion(msg ideBrowserExpandMsg) {
	screen := msg.screen
	screen.pending, screen.message = false, ""
	if msg.err != nil {
		screen.message = msg.err.Error()
		return
	}
	b := screen.browser
	if screen.pathAction != "" {
		msg.dir.foldersOnly(false)
	}
	children := msg.dir.entries
	if len(children) > 0 && children[0].parent {
		children = children[1:]
	}
	if remaining := max(0, editorLimit(config.EditorEntries)-len(b.dir.entries)); len(children) > remaining {
		children = children[:remaining]
		msg.dir.limited = true
	}
	if msg.dir.limited {
		screen.message = uiText("folder_listing_limited")
	}
	entry := &b.dir.entries[msg.index]
	entry.expanded = true
	prefix := entry.treePrefix
	if entry.depth > 0 || b.dir.entries[0].parent {
		if entry.lastChild {
			prefix += "    "
		} else {
			prefix += "│   "
		}
	}
	for i := range children {
		children[i].depth = entry.depth + 1
		children[i].treePrefix = prefix
		children[i].lastChild = i == len(children)-1
	}
	b.dir.entries = slices.Insert(b.dir.entries, msg.index+1, children...)
}

func (m *Model) useIDEBrowserSelection(forward bool) tea.Cmd {
	screen := m.ide
	browser := screen.browser
	if forward && m.mode != modeChat {
		screen.message = uiText("return_to_chat_to_unlock")
		return nil
	}
	if forward && m.orch.IsBusy() {
		screen.message = uiText("wait_for_the_active_turn")
		return nil
	}
	marks := maps.Clone(browser.marks)
	var roots []string
	for path, marked := range marks {
		if marked {
			roots = append(roots, path)
		}
	}
	if forward && len(roots) == 0 && browser.cursor < len(browser.dir.entries) {
		entry := browser.dir.entries[browser.cursor]
		if !entry.parent {
			roots = append(roots, entry.path)
			marks[entry.path] = true
		}
	}
	if len(roots) == 0 {
		if forward {
			screen.message = uiText("select_or_mark_files_to")
		} else {
			screen.message = uiText("mark_files_or_folders_with")
		}
		return nil
	}

	slices.Sort(roots)
	screen.pending, screen.message = true, uiText("reading_selected_files")
	orch, lowMem := m.orch, iphoneMode.Load()
	return func() tea.Msg {
		msg := ideBrowserActionMsg{screen: screen, forward: forward}
		selection, err := tools.CollectTextSelection(screen.ctx, orch.Paths.WorkspaceDir(), roots, func(path string) bool {
			return ideMarked(marks, path)
		}, lowMem, forward)
		if err != nil {
			msg.err = err
			return msg
		}
		if selection.Files == 0 {
			msg.message = uiText("no_supported_files_in_the")
			if selection.Limited {
				msg.message += uiText("within_the_size_limit")
			}
			msg.forward = false
			return msg
		}
		count := fmt.Sprintf(uiText("d_files"), selection.Files)
		if selection.Files == 1 {
			count = uiText("one_file")
		}
		note := ""
		if selection.Limited {
			note = uiText("selection_limit_reached")
		}
		if forward {
			if err := screen.ctx.Err(); err != nil {
				msg.err = err
				return msg
			}
			msg.message = uiText("forwarded") + count + note
			msg.err = orch.SubmitFileSelection(msg.message, selection)
		} else {
			msg.message = uiText("copied") + count + uiText("as_text") + note
			msg.err = copyTextToClipboard(screen.ctx, selection.Text)
		}
		return msg
	}
}

func (e ideBrowserEntry) icon(nerd bool) string {
	if e.parent {
		return "↰ "
	}
	if !nerd {
		if e.directory {
			if e.expanded {
				return "▾ "
			}
			return "▸ "
		}
		return ""
	}
	if e.directory {
		if e.expanded {
			return "\uf07c "
		}
		return "\uf07b "
	}
	return e.fileGlyph + " "
}

func (m *Model) renderIDEBrowser(b *ideBrowser, width, height int) (title, footer string, lines []string) {
	title = uiText("files") + cleanMCPText(b.dir.path)
	rows := max(1, height-3)
	if b.cursor < b.top {
		b.top = b.cursor
	} else if b.cursor >= b.top+rows {
		b.top = b.cursor - rows + 1
	}
	b.top = min(b.top, max(0, len(b.dir.entries)-rows))
	marked := 0
	for _, mark := range b.marks {
		if mark {
			marked++
		}
	}
	markStyle := filledStyle(m.sty.Palette.BgLessVisible).Width(width)
	tick := lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E")).Bold(true).Render("✓")
	pointerStyle := m.sty.DialogTitle.Bold(true)
	guideStyle := m.sty.DialogHint.Foreground(lipgloss.Color(m.sty.Palette.FgMoreSubtle))
	nerd := m.idePreferences.NerdIcons
	hasParent := len(b.dir.entries) > 0 && b.dir.entries[0].parent
	for i := b.top; i < min(len(b.dir.entries), b.top+rows); i++ {
		entry := b.dir.entries[i]
		guide := ""
		depth := entry.depth
		if hasParent && !entry.parent {
			depth++
		}
		if depth > 0 && width >= 10 {
			branch := "├── "
			if entry.lastChild {
				branch = "╰── "
			}
			prefix := entry.treePrefix
			columns := ideBrowserLevelWidth * (depth - 1)
			visibleColumns := (width - 10) / ideBrowserLevelWidth * ideBrowserLevelWidth
			if columns > visibleColumns {
				prefix = ansi.Cut(prefix, columns-visibleColumns, columns)
			}
			// The branch starts in the icon column of its parent folder.
			if hasParent {
				prefix = "  " + prefix
			}
			guide = guideStyle.Render(prefix + branch)
		}
		focused := i == b.cursor
		name := strings.ReplaceAll(cleanMCPText(entry.name), "\n", "�")
		if entry.directory {
			name += "/"
		}
		icon := entry.icon(nerd)
		suffix := ""
		isMarked := !entry.parent && ideMarked(b.marks, entry.path)
		if isMarked {
			suffix = " " + tick
		}
		if focused {
			suffix += pointerStyle.Render(" ◀")
		}
		available := width - ansi.StringWidth(guide) - ansi.StringWidth(icon) - ansi.StringWidth(suffix)
		if focused {
			name = m.rollLine("browser.selected", name, available, false)
		} else {
			name = TruncateANSI(name, available, "…")
		}
		if entry.directory {
			name = icon + m.sty.DialogTitle.Render(name)
		} else {
			name = m.sty.ideFileName.Render(icon + name)
		}
		row := guide + name + suffix
		if isMarked {
			row = markStyle.Render(TruncateANSI(row, width, ""))
		}
		lines = append(lines, row)
	}
	if len(lines) == 0 {
		lines = append(lines, "  "+uiText("empty_directory"))
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	status := fmt.Sprintf(uiText("d_marks_enter_open_space"), marked)
	footer = uiText("m_mark_ctrl_c_copy")
	if m.ide != nil && m.ide.pathAction != "" {
		title = idePathActionTitle(m.ide.pathAction) + " · " + cleanMCPText(b.dir.path)
		status = uiText("folder_tree_keys")
		footer = uiText("folder_choose_keys")
	}
	if b.dir.limited {
		status += uiText("ide_listing_limited")
	}
	lines = append(lines, m.sty.DialogHint.Render(m.rollLine("browser.status", status, width, false)))
	return title, footer, lines
}
