package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

type ideScreen struct {
	ctx              context.Context
	cancel           context.CancelFunc
	path             textinput.Model
	creating         bool
	pickerOwner      *ideScreen
	pickerBrowser    *ideBrowser
	pathAction       string
	pathBase         string
	tableCopyActive  bool
	tableCopies      []ideTableCopy
	browser          *ideBrowser
	git              *ideGit
	gitOwner         *ideScreen
	returnBrowser    *ideBrowser
	buffer           *ideBuffer
	table            *ideTable
	disk             ideDiskFile
	opened           ideDiskFile
	tableDraft       *ideDiskFile
	tableUndo        []ideDiskFile
	tableRedo        []ideDiskFile
	change           *ideExternalChange
	showDiff         bool
	diffHidden       bool
	diffUpdating     bool
	diffKeys         []tea.KeyMsg
	diffOffset       int
	diffColumn       int
	diskConflict     bool
	confirmOverwrite bool
	refreshAfterSave bool
	search           *ideSearch
	jump             *textinput.Model
	terminal         *ideTerminal
	editorVisible    bool
	outputOffset     int
	pending          bool
	dragging         bool
	confirmExit      bool
	message          string
}

type ideOpenedMsg struct {
	screen *ideScreen
	buffer *ideBuffer
	table  *ideTable
	disk   ideDiskFile
	dir    *ideDirectory
	prefs  *idePreferences
	err    error
}

type ideSavedMsg struct {
	screen   *ideScreen
	saved    bool
	disk     ideDiskFile
	change   *ideExternalChange
	terminal *ideTerminal
	err      error
}

type ideClipboardMsg struct {
	screen     *ideScreen
	text       string
	paste, cut bool
	tableCopy  bool
	err        error
}

type ideTickMsg struct{ terminal *ideTerminal }

func (m *Model) openIDE(path string) tea.Cmd {
	return m.openIDEScreen(path, false)
}

func (m *Model) openIDEScreen(path string, creating bool) tea.Cmd {
	return m.openIDEFileScreen(path, creating, nil)
}

func (m *Model) openIDEFileScreen(path string, creating bool, gitOwner *ideScreen) tea.Cmd {
	limit := editorLimit(config.EditorTabs)
	if path != "" && !creating && gitOwner == nil {
		if !filepath.IsAbs(path) {
			path = filepath.Join(m.orch.Paths.WorkspaceDir(), path)
		}
		if screen := m.ideFileScreen(filepath.Clean(path)); screen != nil {
			return m.activateIDE(screen)
		}
	}
	if len(m.ideScreens) >= limit {
		return m.showToast(toastWarn, fmt.Sprintf(uiText("close_an_ide_tab_first"), limit))
	}
	screen := &ideScreen{path: textinput.New(), gitOwner: gitOwner}
	screen.ctx, screen.cancel = context.WithCancel(context.Background())
	screen.path.Placeholder = uiText("path_relative_to_the_workspace")
	screen.path.Prompt = uiText("ide_new_file_prompt")
	screen.path.Width = max(1, m.width-8)
	screen.path.CharLimit = editorLimit(config.EditorInput)
	m.ide = screen
	m.ideScreens = append(m.ideScreens, screen)
	m.overlay = overlayIDE
	focus := screen.path.Focus()
	if creating {
		screen.beginNewFile(path)
		return focus
	}
	if path == "" {
		path = m.orch.Paths.WorkspaceDir()
	}
	screen.path.SetValue(path)
	return tea.Batch(focus, m.loadIDEFile(path))
}

func (m *Model) ideFileScreen(path string) *ideScreen {
	for _, screen := range m.ideScreens {
		if screen.disk.path == path {
			return screen
		}
	}
	return nil
}

func (m *Model) activateIDE(screen *ideScreen) tea.Cmd {
	m.ide, m.overlay = screen, overlayIDE
	screen.path.Width = max(1, m.width-8)
	if screen.inExecution() {
		return tea.Batch(m.watchIDETerminal(screen.terminal), resizeIDETerminal(screen.terminal, m.width, m.ideBodyRows(m.ideViewHeight())), m.checkIDEChanges(nil), m.queuedIDEDiffKey(screen))
	}
	return tea.Batch(m.checkIDEChanges(nil), m.queuedIDEDiffKey(screen))
}

func (s *ideScreen) inExecution() bool {
	return s.terminal != nil && !s.editorVisible
}

func (m *Model) toggleIDE() tea.Cmd {
	if m.overlay == overlayIDE {
		m.overlay = overlayNone
		return nil
	}
	if m.ide != nil {
		return m.activateIDE(m.ide)
	}
	return m.openIDE("")
}

func (s *ideScreen) beginNewFile(dir string) {
	s.creating = true
	s.message = ""
	s.path.Prompt = uiText("ide_new_file_prompt")
	s.path.Placeholder = uiText("ide_new_file_placeholder")
	s.path.SetValue(dir + string(filepath.Separator))
	s.path.CursorEnd()
}

func (m *Model) loadIDEFile(path string) tea.Cmd {
	screen := m.ide
	creating := screen.creating
	editingConflict := screen.gitOwner != nil
	if !editingConflict {
		path = strings.TrimSpace(path)
	}
	if path == "" {
		screen.message = uiText("enter_a_file_path")
		return nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(m.orch.Paths.WorkspaceDir(), path)
	}
	screen.pending, screen.message = true, uiText("opening_file")
	limit := ideFileLimit()
	loadPreferences := m.idePreferences == nil
	return func() tea.Msg {
		msg := ideOpenedMsg{screen: screen}
		if loadPreferences {
			prefs := loadIDEPreferences()
			msg.prefs = &prefs
		}
		if creating {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				if err == nil {
					err = fmt.Errorf(uiText("ide_new_file_exists"), path)
				}
				msg.err = err
				return msg
			}
		}
		if editingConflict {
			actual, err := filepath.EvalSymlinks(path)
			if err != nil || actual != path {
				msg.err = fmt.Errorf("%s", uiText("ide_git_conflict_regular_file"))
				return msg
			}
		}
		if info, err := os.Stat(path); !editingConflict && !creating && err == nil && info.IsDir() {
			msg.dir, msg.err = readIDEDirectory(screen.ctx, path, iphoneMode.Load())
			return msg
		}
		disk, err := readIDEDiskFile(path, limit)
		msg.disk, msg.err = disk, err
		if creating && disk.exists {
			msg.err = fmt.Errorf(uiText("ide_new_file_exists"), path)
			return msg
		}
		if err == nil {
			if !editingConflict && strings.EqualFold(filepath.Ext(path), ".csv") && disk.exists {
				msg.table, msg.err = parseIDETable(screen.ctx, disk.text)
			} else {
				msg.buffer, msg.err = disk.openBuffer(limit)
			}
		}
		return msg
	}
}

func (m *Model) closeIDE() {
	if index := m.removeIDEScreen(m.ide); index >= 0 {
		m.ide, m.overlay = nil, overlayNone
		if len(m.ideScreens) != 0 {
			m.ide = m.ideScreens[min(index, len(m.ideScreens)-1)]
		}
	}
}

func (m *Model) removeIDEScreen(screen *ideScreen) int {
	index := slices.Index(m.ideScreens, screen)
	if index >= 0 {
		screen.cancel()
		m.ideScreens = slices.Delete(m.ideScreens, index, index+1)
	}
	return index
}

func (m *Model) shutdownIDE() {
	for _, screen := range m.ideScreens {
		screen.cancel()
		if t := screen.terminal; t != nil {
			if finished, _ := t.status(); !finished {
				t.process.Stop()
			}
		}
	}
	m.ideScreens, m.ide = nil, nil
}

func (m *Model) saveIDE(run bool) tea.Cmd {
	screen := m.ide
	buffer := screen.buffer
	if screen.diskConflict && !screen.confirmOverwrite {
		screen.confirmOverwrite = true
		screen.message = uiText("file_changed_on_disk_ctrl")
		return nil
	}
	disk, opened, draft := screen.disk, screen.opened, screen.tableDraft
	if buffer == nil && draft == nil {
		return nil
	}
	overwrite := screen.confirmOverwrite && !run
	screen.confirmOverwrite = false
	if screen.diskConflict && !overwrite {
		screen.message = uiText("resolve_the_disk_change_with")
		return nil
	}
	width, height := max(1, m.width), max(1, m.ideBodyRows(m.ideViewHeight()))
	team := m.orch.Paths.TeamDir()
	screen.pending, screen.message = true, uiText("saving_file")
	if run {
		screen.message = uiText("starting_execution")
	}
	return func() tea.Msg {
		current, err := readIDEDiskFile(disk.path, ideFileLimit())
		if err != nil {
			return ideSavedMsg{screen: screen, err: err}
		}
		if !sameIDEDiskContent(disk, current) {
			return ideExternalMsg{results: []ideExternalResult{buildIDEExternal(ideExternalResult{screen: screen, fromSave: true}, disk, current, opened, buffer == nil, false)}}
		}
		if draft != nil || buffer.dirty {
			if draft != nil {
				current.text = draft.text
			} else {
				current.text = buffer.fileText()
			}
			if err := config.AtomicWriteFile(disk.path, []byte(current.text), current.perm); err != nil {
				return ideSavedMsg{screen: screen, err: err}
			}
			current.exists = true
			if info, err := os.Stat(disk.path); err == nil {
				current.mod = info.ModTime()
			}
		}
		msg := ideSavedMsg{screen: screen, saved: true, disk: current,
			change: describeIDEDiff(screen.ctx, opened, current, buffer == nil, nil)}
		if run && screen.ctx.Err() == nil {
			msg.terminal, msg.err = startIDETerminal(screen.ctx, disk.path, team, width, height)
		}
		return msg
	}
}

func (m *Model) watchIDETerminal(terminal *ideTerminal) tea.Cmd {
	if terminal.tickScheduled {
		return nil
	}
	terminal.tickScheduled = true
	delay := 60 * time.Millisecond
	if iphoneMode.Load() {
		delay = 150 * time.Millisecond
	}
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return ideTickMsg{terminal}
	})
}

func resizeIDETerminal(terminal *ideTerminal, width, rows int) tea.Cmd {
	return func() tea.Msg {
		_ = terminal.process.Resize(max(1, width), max(1, rows))
		return nil
	}
}

func (m *Model) handleIDEKey(key tea.KeyMsg) tea.Cmd {
	s := m.ide
	if s == nil {
		return nil
	}
	s.dragging = false
	if s.git != nil {
		return m.handleIDEGitKey(key)
	}
	if s.pathAction != "" && !s.creating {
		return m.folderPickerKey(key)
	}
	if s.pathAction == "" && key.Type == tea.KeyCtrlG && !key.Alt && !key.Paste {
		if owner := m.gitConflictOwner(); owner != nil {
			return m.returnToGitConflicts(owner)
		}
		return m.openIDEGit()
	}
	if s.creating && !s.pending {
		switch key.Type {
		case tea.KeyEsc:
			if s.pathAction != "" && (s.browser != nil || s.pickerBrowser != nil) {
				s.creating, s.message = false, ""
				if s.browser != nil {
					s.pathBase = s.browser.dir.path
				}
				s.path.Blur()
				return nil
			}
			s.pathAction = ""
			if s.browser == nil {
				m.closeIDE()
				if m.ide != nil {
					return m.activateIDE(m.ide)
				}
			} else {
				s.creating = false
				s.message = ""
				s.path.Blur()
			}
			return nil
		case tea.KeyEnter:
			if s.pathAction != "" {
				return m.submitIDEPathAction()
			}
			return m.loadIDEFile(s.path.Value())
		}
		var cmd tea.Cmd
		s.path, cmd = s.path.Update(key)
		return cmd
	}
	if key.Type == tea.KeyCtrlU && !s.pending && !s.inExecution() && s.search == nil && s.jump == nil {
		if s.browser != nil {
			s.beginNewFile(s.browser.dir.path)
			return s.path.Focus()
		}
		dir := m.orch.Paths.WorkspaceDir()
		if s.disk.path != "" {
			dir = filepath.Dir(s.disk.path)
		}
		return m.openIDEScreen(dir, true)
	}
	switch key.String() {
	case "ctrl+o":
		return m.openIDE("")
	case "alt+enter", "ctrl+t":
		if s.terminal != nil && s.search == nil && s.jump == nil {
			s.editorVisible = !s.editorVisible
			return m.activateIDE(s)
		}
	case "alt+left", "alt+right", "ctrl+p", "ctrl+n":
		if index := slices.Index(m.ideScreens, s); index >= 0 {
			if len(m.ideScreens) > 1 && s.search == nil && s.jump == nil {
				step := 1
				if key.String() == "alt+left" || key.String() == "ctrl+p" {
					step = -1
				}
				return m.activateIDE(m.ideScreens[(index+step+len(m.ideScreens))%len(m.ideScreens)])
			}
		}
	}
	if s.pending {
		if s.diffUpdating {
			switch key.String() {
			case "ctrl+z", "ctrl+y", "ctrl+s":
				if len(s.diffKeys) < 32 {
					s.diffKeys = append(s.diffKeys, key)
				}
			case "ctrl+d":
				s.diffHidden, s.showDiff = s.showDiff, !s.showDiff
			}
		}
		if s.browser != nil && key.Type == tea.KeyEsc {
			m.closeIDE()
		}
		return nil
	}
	if key.String() == "ctrl+d" && !s.inExecution() && s.search == nil && s.jump == nil && s.disk.path != "" {
		s.diffHidden, s.showDiff, s.message = s.showingDiff(), !s.showingDiff(), ""
		if s.showDiff && !s.diskConflict && s.buffer != nil && s.buffer.dirty {
			return m.refreshIDEUndoDiff()
		}
		return nil
	}
	if s.showingDiff() {
		switch key.String() {
		case "esc":
			s.showDiff, s.diffHidden = false, true
			return nil
		case "b", "B":
			if s.change.csv != nil {
				m.idePreferences.CSVBorders = !m.idePreferences.CSVBorders
				return m.saveIDEPreferences()
			}
			return nil
		case "ctrl+z", "ctrl+y":
			if s.diskConflict {
				s.message = uiText("local_edits_kept_close_the")
				return nil
			}
		case "ctrl+s":
			return m.saveIDE(false)
		default:
			s.diffKey(key.String(), m.width, max(1, m.ideBodyRows(m.ideViewHeight())), m.idePreferences.CSVBorders)
			return nil
		}
	}
	if t := s.terminal; s.inExecution() {
		finished, _ := t.status()
		switch key.String() {
		case "ctrl+c":
			return nil
		case "ctrl+a":
			key.Type = tea.KeyCtrlC // Send the foreground program's interrupt byte.
		case "ctrl+e":
			if !finished {
				s.message = uiText("stopping")
				return func() tea.Msg { t.process.Stop(); return nil }
			}
			return nil
		case "esc":
			if finished {
				s.terminal = nil
				s.message = ""
				return nil
			}
		case "ctrl+r":
			if finished {
				s.terminal = nil
				return m.saveIDE(true)
			}
		}
		if finished {
			switch key.String() {
			case "up":
				s.outputOffset++
			case "down":
				s.outputOffset = max(0, s.outputOffset-1)
			case "pgup":
				s.outputOffset += max(1, m.ideBodyRows(m.ideViewHeight()))
			case "pgdown":
				s.outputOffset = max(0, s.outputOffset-max(1, m.ideBodyRows(m.ideViewHeight())))
			}
		}
		if !finished {
			if input := t.keyBytes(key); len(input) > 0 {
				if len(input) > editorLimit(config.EditorTerminalPaste) {
					s.message = uiText("paste_is_too_large_for")
					return nil
				}
				select {
				case t.input <- input:
					s.message = ""
				default:
					s.message = uiText("terminal_input_is_busy")
				}
			}
		}
		return nil
	}

	if s.search != nil {
		return m.handleIDESearchKey(key)
	}
	if s.jump != nil {
		return m.handleIDEJumpKey(key)
	}

	if b := s.buffer; b != nil && b.isMarkdown() {
		if key.Type == tea.KeyCtrlE && !key.Alt && !key.Paste {
			s.message, s.confirmExit, s.confirmOverwrite = "", false, false
			if b.preview == nil {
				b.preview = &ideMarkdownPreview{Model: viewport.New(0, 0)}
			} else {
				b.preview = nil
			}
			return nil
		}
		if v := b.preview; v != nil {
			switch key.Type {
			case tea.KeyEsc:
				b.preview = nil
			case tea.KeyHome:
				v.GotoTop()
			case tea.KeyEnd:
				v.GotoBottom()
			case tea.KeyCtrlS:
				return m.saveIDE(false)
			default:
				var cmd tea.Cmd
				v.Model, cmd = v.Update(key)
				return cmd
			}
			return nil
		}
	}

	if key.String() == "esc" {
		if s.table != nil && s.table.selected {
			s.table.clearSelection()
			return nil
		}
		if s.buffer != nil && s.buffer.marked {
			s.buffer.marked, s.confirmExit = false, false
			return nil
		}
		if (s.buffer != nil && s.buffer.dirty || s.tableDraft != nil) && !s.confirmExit {
			s.confirmExit = true
			s.message = uiText("unsaved_changes_ctrl_s_saves")
		} else if s.returnBrowser != nil && s.disk.path != "" {
			terminal := s.terminal
			s.browser, s.returnBrowser = s.returnBrowser, nil
			s.buffer, s.table, s.search = nil, nil, nil
			s.terminal, s.editorVisible = nil, false
			s.disk, s.opened = ideDiskFile{}, ideDiskFile{}
			s.showDiff, s.diffHidden, s.tableUndo, s.tableRedo = false, false, nil, nil
			s.diffKeys = nil
			s.tableDraft, s.change, s.diskConflict, s.confirmOverwrite = nil, nil, false, false
			s.confirmExit, s.message = false, ""
			if terminal != nil {
				if finished, _ := terminal.status(); !finished {
					return func() tea.Msg { terminal.process.Stop(); return nil }
				}
			}
		} else {
			owner := m.gitConflictOwner()
			m.closeIDE()
			if owner != nil {
				return m.returnToGitConflicts(owner)
			}
		}
		return nil
	}
	s.confirmExit = false
	s.message = ""
	if key.String() != "ctrl+s" {
		s.confirmOverwrite = false
	}
	if s.browser != nil {
		return m.handleIDEBrowserKey(key)
	}
	if s.table != nil {
		switch key.String() {
		case "ctrl+z", "ctrl+y":
			return m.restoreIDETable(key.Type == tea.KeyCtrlY)
		case "ctrl+s":
			return m.saveIDE(false)
		}
		return m.handleIDETableKey(key)
	}
	if s.buffer == nil {
		if key.Type == tea.KeyEnter {
			return m.loadIDEFile(s.path.Value())
		}
		var cmd tea.Cmd
		s.path, cmd = s.path.Update(key)
		return cmd
	}

	b := s.buffer
	width := max(1, m.width-b.gutterWidth())
	if b.moveForKey(key, width, max(1, m.ideBodyRows(m.ideViewHeight()))) {
		b.manualScroll = false
		return nil
	}
	var insert string
	switch key.String() {
	case "ctrl+f":
		return m.openIDESearch()
	case "ctrl+l":
		return m.openIDEJump()
	case "ctrl+s":
		return m.saveIDE(false)
	case "ctrl+r":
		if s.terminal != nil {
			if finished, _ := s.terminal.status(); !finished {
				s.editorVisible = false
				return m.activateIDE(s)
			}
			s.terminal, s.editorVisible = nil, false
		}
		return m.saveIDE(true)
	case "ctrl+w":
		b.hardWrap = !b.hardWrap
		b.top.part, b.left = 0, 0
		m.idePreferences.HardWrap = b.hardWrap
		return m.saveIDEPreferences()
	case "ctrl+a":
		b.manualScroll = false
		b.anchor, b.marked = idePoint{}, true
		b.row = len(b.lines) - 1
		b.col = len(b.lines[b.row].text)
	case "backspace", "delete":
		b.manualScroll = false
		b.deleteAtCursor(key.Type == tea.KeyBackspace)
	case "ctrl+z", "ctrl+y":
		if !b.applyHistory(key.Type == tea.KeyCtrlY) {
			s.message = uiText("no_more_edits")
		} else {
			b.manualScroll = false
			if s.showDiff {
				return m.refreshIDEUndoDiff()
			}
		}
	case "enter":
		insert = "\n"
	case "tab", "shift+tab", "ctrl+]":
		if key.Type == tea.KeyShiftTab || b.selection() != nil {
			if !b.indent(key.Type == tea.KeyShiftTab) {
				s.message = uiText("edit_exceeds_the_buffer_limit")
			} else {
				b.manualScroll = false
			}
		} else {
			insert = "\t"
		}
	case "ctrl+c", "ctrl+x", "ctrl+v":
		return m.ideClipboard(s, key.Type)
	default:
		if key.Type == tea.KeyRunes || key.Type == tea.KeySpace {
			insert = string(key.Runes)
		}
	}
	if insert != "" {
		if b.insert(insert, width, !key.Paste) {
			b.manualScroll = false
		} else {
			s.message = uiText("edit_exceeds_the_buffer_limit")
		}
	}
	return nil
}

func (m *Model) openIDEJump() tea.Cmd {
	input := textinput.New()
	input.Prompt = fmt.Sprintf(uiText("go_to_line_1_d"), len(m.ide.buffer.lines))
	input.CharLimit = 10
	m.ide.jump = &input
	return m.ide.jump.Focus()
}

func (m *Model) handleIDEJumpKey(key tea.KeyMsg) tea.Cmd {
	s := m.ide
	s.message = ""
	switch key.Type {
	case tea.KeyEsc, tea.KeyCtrlL:
		s.jump = nil
	case tea.KeyEnter:
		line, err := strconv.Atoi(strings.TrimSpace(s.jump.Value()))
		if err != nil || line < 1 || line > len(s.buffer.lines) {
			s.message = uiText("enter_a_line_number_in")
			return nil
		}
		b := s.buffer
		b.row, b.col = line-1, 0
		b.marked, b.manualScroll = false, false
		s.jump = nil
	default:
		var cmd tea.Cmd
		*s.jump, cmd = s.jump.Update(key)
		return cmd
	}
	return nil
}

func (m *Model) ideClipboard(screen *ideScreen, key tea.KeyType) tea.Cmd {
	if key == tea.KeyCtrlV {
		screen.pending = true
		return func() tea.Msg {
			text, err := clipboard.ReadAll()
			return ideClipboardMsg{screen: screen, text: text, paste: true, err: err}
		}
	}
	selection := screen.buffer.selection()
	if selection == nil {
		screen.message = uiText("select_text_to_copy")
		return nil
	}
	text := screen.buffer.textRange(selection.start, selection.end)
	screen.pending = true
	return func() tea.Msg {
		return ideClipboardMsg{screen: screen, cut: key == tea.KeyCtrlX, err: copyTextToClipboard(screen.ctx, text)}
	}
}

func (m *Model) finishIDEClipboard(msg ideClipboardMsg) {
	screen := msg.screen
	screen.pending = false
	if msg.err != nil {
		screen.message = msg.err.Error()
		return
	}
	switch {
	case msg.paste:
		if !screen.buffer.insert(msg.text, max(1, m.width-screen.buffer.gutterWidth()), false) {
			screen.message = uiText("edit_exceeds_the_buffer_limit")
		} else {
			screen.buffer.manualScroll = false
		}
	case msg.cut:
		screen.buffer.deleteAtCursor(false)
		screen.buffer.manualScroll = false
		screen.message = uiText("cut_selection")
	default:
		screen.message = uiText("copied_selection")
	}
}

// Clear on navigation, without erasing the screen for cursor moves and ticks.
func (m *Model) iphoneIDEView() any {
	s := m.ide
	if !m.usesPrimaryChat() || m.overlay != overlayIDE || s == nil {
		return nil
	}
	switch {
	case s.git != nil:
		g := s.git
		return struct {
			screen                  *ideGit
			tab                     ideGitTab
			detail                  *ideGitDetail
			form                    *ideGitForm
			confirm                 *ideGitConfirmation
			picker, conflicts, busy bool
			allChanges, staged      bool
		}{g, g.tab, g.detail, g.form, g.confirm, g.detail != nil && g.detail.picking, g.resolving, g.busy, g.allChanges, g.staged}
	case s.creating:
		return &s.path
	case s.inExecution():
		return s.terminal
	case s.showingDiff():
		return s.change
	case s.search != nil:
		return s.search
	case s.jump != nil:
		return s.jump
	case s.table != nil:
		return s.table
	case s.buffer != nil:
		return s.buffer
	case s.browser != nil:
		return s.browser.dir
	default:
		return s
	}
}

func (m *Model) renderIDE(width, height int) string {
	s := m.ide
	if s.git != nil {
		return m.renderIDEGit(s.git, width, height)
	}
	title, footer := "IDE", uiText("enter_open_esc_close")
	var body []string
	rows := m.ideBodyRows(height)
	switch {
	case s.creating:
		title = uiText("ide_new_file_title")
		if s.pathAction != "" {
			title = idePathActionTitle(s.pathAction)
		}
		footer = uiText("ide_new_file_keys")
		body = []string{s.path.View()}
		if s.pathAction != "" {
			title += " · " + s.pathBase
			footer = uiText("folder_input_keys")
		}
	case s.inExecution():
		title = uiText("execution") + filepath.Base(s.buffer.path)
		footer = uiText("ctrl_t_editor_ctrl_a")
		if finished, err := s.terminal.status(); finished {
			footer = uiText("exit_0_ctrl_r_run")
			if err != nil {
				footer = fmt.Sprintf(uiText("v_ctrl_r_run_again"), err)
			}
		}
		body, s.outputOffset = s.terminal.output(width, rows, s.outputOffset)
	case s.showingDiff():
		title = uiText("changes_since_open") + filepath.Base(s.disk.path)
		footer = uiText("ctrl_d_hide_diff_ctrl_138")
		switch {
		case s.change.csv != nil:
			title += " · " + s.change.csv.summary()
			footer = uiText("ctrl_d_hide_diff_ctrl_137")
			body = s.renderCSVChanges(m.sty, width, rows, m.idePreferences.CSVBorders)
		case s.change.csvError != "":
			body = []string{m.sty.DialogHint.Render(cleanMCPText(s.change.csvError))}
		default:
			if !s.change.tooManyLines {
				title += fmt.Sprintf(" (+%d / −%d)", s.change.added, s.change.removed)
			}
			body = s.renderDiff(m.sty, width, rows)
		}
	case s.table != nil:
		title = uiText("csv") + filepath.Base(s.disk.path)
		if s.tableDraft != nil {
			title += " ●"
		}
		footer = uiText("shift_arrows_select_space_mark")
		body = s.table.render(m.sty, width, rows, m.idePreferences.CSVBorders)
	case s.buffer != nil:
		b := s.buffer
		title = uiText("ide") + filepath.Base(b.path)
		if m.gitConflictOwner() != nil {
			title = fmt.Sprintf(uiText("ide_git_conflict_editor_title"), filepath.Base(b.path))
		}
		if b.dirty {
			title += " ●"
		}
		wrap := uiText("wrap_soft")
		if b.hardWrap {
			wrap = uiText("wrap_hard")
		}
		footer = wrap + uiText("wrap_ctrl_w_ctrl_l")
		if s.search != nil {
			title += uiText("ide_find_replace_title")
			matchCase := uiText("match_case_off")
			if m.idePreferences.MatchCase {
				matchCase = uiText("match_case_on")
			}
			footer = uiText("match_case") + matchCase + uiText("ctrl_t_tab_field_ctrl")
			perField := min(2, rows/2)
			if perField > 0 {
				body = b.render(m.sty, width, rows-2*perField, s.search.match)
				for len(body) < rows-2*perField {
					body = append(body, "")
				}
				for _, field := range []*textarea.Model{&s.search.input, &s.search.replacement} {
					field.SetHeight(perField)
					field.SetWidth(max(1, width-1))
					body = append(body, strings.Split(field.View(), "\n")...)
				}
			} else {
				body = []string{s.search.activeInput().View()}
			}
		} else if v := b.preview; v != nil {
			if v.Width != width || v.theme != m.sty.ThemeName || v.revision != b.revision {
				v.Width, v.theme, v.revision = width, m.sty.ThemeName, b.revision
				v.SetContent(RenderMarkdown(m.sty, strings.ReplaceAll(b.fileText(), "\r\n", "\n"), width))
			}
			v.Height = rows
			v.SetYOffset(v.YOffset)
			body = strings.Split(v.View(), "\n")
			footer = uiText("ide_md_preview_keys")
		} else {
			body = b.render(m.sty, width, rows, b.selection())
			if b.isMarkdown() {
				footer = uiText("ide_md_preview") + "  " + footer
			}
			if m.gitConflictOwner() != nil {
				footer = uiText("ide_git_conflict_editor_keys")
			}
		}
	case s.browser != nil:
		title, footer, body = m.renderIDEBrowser(s.browser, width, height-m.ideTabRows(height))
	default:
		body = []string{s.path.View()}
	}
	if s.change != nil && !s.showingDiff() && !s.inExecution() {
		title += uiText("ide_diff_shortcut")
	}
	if s.jump != nil {
		s.jump.Width = max(1, min(s.jump.CharLimit, width-len(s.jump.Prompt)-1))
		footer = s.jump.View()
		if s.message != "" {
			footer += "  " + s.message
		}
	} else if s.message != "" {
		footer = s.message
	}
	if s.pathAction == "" && !s.creating && s.jump == nil && s.search == nil {
		title += uiText("ide_git_shortcut")
		if !s.inExecution() {
			title += uiText("ide_new_file_shortcut")
		}
		if len(m.ideScreens) <= 1 {
			title += uiText("ide_new_tab_shortcut")
		} else {
			title += uiText("ide_switch_tabs_shortcut")
		}
	}
	lines := []string{m.sty.HeaderTitle.Render(m.rollLine("ide.title", oneLine(title), width, false))}
	if m.ideTabRows(height) != 0 {
		lines = append(lines, m.renderIDETabs(width))
	}
	for i := 0; i < rows; i++ {
		if i < len(body) {
			lines = append(lines, TruncateANSI(body[i], width, "…"))
		} else {
			lines = append(lines, "")
		}
	}
	if height > 1 {
		if s.jump == nil {
			footer = m.rollLine("ide.footer", oneLine(footer), width, false)
		} else {
			footer = TruncateANSI(footer, width, "…")
		}
		lines = append(lines, m.sty.DialogHint.Render(footer))
	}
	return strings.Join(lines, "\n")
}
