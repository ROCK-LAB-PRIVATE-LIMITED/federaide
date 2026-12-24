package tui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/config"
)

type ideDiffLine struct {
	text   string
	kind   byte
	number int
}

type ideExternalChange struct {
	before, after  ideDiskFile
	lines          []ideDiffLine
	added, removed int
	tooManyLines   bool
	csv            *ideCSVChanges
	csvError       string
}

type ideExternalResult struct {
	screen     *ideScreen
	change     *ideExternalChange
	cumulative *ideExternalChange
	edit       ideEdit
	buffer     *ideBuffer
	table      *ideTable
	tableErr   error
	err        error
	fromSave   bool
}

type ideExternalMsg struct {
	tool    *ToolCallItem
	results []ideExternalResult
}

type ideTableRestoreMsg struct {
	screen *ideScreen
	target ideDiskFile
	redo   bool
	change *ideExternalChange
	table  *ideTable
	err    error
}

type ideUndoDiffMsg struct {
	screen *ideScreen
	change *ideExternalChange
}

type ideDiffKeyMsg struct{ screen *ideScreen }

func (m *Model) queuedIDEDiffKey(screen *ideScreen) tea.Cmd {
	if screen != m.ide || m.overlay != overlayIDE || screen.pending || len(screen.diffKeys) == 0 {
		return nil
	}
	return func() tea.Msg { return ideDiffKeyMsg{screen} }
}

func (s *ideScreen) showingDiff() bool {
	return s.showDiff && s.change != nil && !s.inExecution() && s.search == nil && s.jump == nil
}

func (s *ideScreen) setIDEDiff(change *ideExternalChange) {
	s.change, s.diffOffset, s.diffColumn = change, 0, 0
	if change != nil && change.csv != nil {
		s.diffColumn = max(0, change.csv.firstColumn-1)
	}
}

func ideDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func diffIDEFiles(before, after ideDiskFile) *ideExternalChange {
	change := &ideExternalChange{before: before, after: after}
	if limit := editorLimit(config.EditorLines); limit != math.MaxInt && (strings.Count(before.text, "\n") > limit || strings.Count(after.text, "\n") > limit) {
		change.tooManyLines = true
		return change
	}
	old, new := ideDiffLines(before.normalized()), ideDiffLines(after.normalized())
	prefix := 0
	for prefix < len(old) && prefix < len(new) && old[prefix] == new[prefix] {
		prefix++
	}
	old, new = old[prefix:], new[prefix:]
	for len(old) > 0 && len(new) > 0 && old[len(old)-1] == new[len(new)-1] {
		old, new = old[:len(old)-1], new[:len(new)-1]
	}
	removed := func(start, end int) {
		for i := start; i < end; i++ {
			change.lines = append(change.lines, ideDiffLine{strings.TrimSuffix(old[i], "\n"), '-', prefix + i + 1})
			change.removed++
		}
	}
	added := func(start, end int) {
		for j := start; j < end; j++ {
			change.lines = append(change.lines, ideDiffLine{strings.TrimSuffix(new[j], "\n"), '+', prefix + j + 1})
			change.added++
		}
	}
	i, j := 0, 0
	for _, match := range ideMatchingLines(old, new) {
		removed(i, match.row)
		added(j, match.col)
		i, j = match.row+1, match.col+1
	}
	// If the comparison reaches its work budget, represent the remaining
	// section as a replacement. The removed and added text is still exact.
	removed(i, len(old))
	added(j, len(new))
	return change
}

// Myers' frontier finds a shortest edit script with a small working set for
// typical edits. The bounded trace avoids quadratic time on large rewrites.
func ideMatchingLines[T comparable](old, new []T) []idePoint {
	m, n := len(old), len(new)
	if m == 0 || n == 0 {
		return nil
	}
	budget := 128
	if iphoneMode.Load() {
		budget = 64
	}
	offset := budget + 1
	frontier := make([]int, 2*offset+1)
	trace := make([][]int, 0, budget)
	work := 0
	for d := 0; d <= budget; d++ {
		for k := -d; k <= d; k += 2 {
			at := offset + k
			x := frontier[at-1] + 1
			if k == -d || k != d && frontier[at-1] < frontier[at+1] {
				x = frontier[at+1]
			}
			y := x - k
			for x < m && y < n && old[x] == new[y] {
				x++
				y++
				work++
				if work >= 100000 {
					return nil
				}
				if iphoneMode.Load() && work%256 == 0 {
					runtime.Gosched()
				}
			}
			frontier[at] = x
			if x >= m && y >= n {
				return ideBacktrackMatches(trace, m, n)
			}
		}
		trace = append(trace, slices.Clone(frontier[offset-d:offset+d+1]))
	}
	return nil
}

func ideBacktrackMatches(trace [][]int, x, y int) []idePoint {
	var matches []idePoint
	for d := len(trace); d > 0; d-- {
		previous := trace[d-1]
		k, center := x-y, d-1
		prevK := k - 1
		if k == -d || k != d && previous[center+k-1] < previous[center+k+1] {
			prevK = k + 1
		}
		prevX := previous[center+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			matches = append(matches, idePoint{x, y})
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		x--
		y--
		matches = append(matches, idePoint{x, y})
	}
	slices.Reverse(matches)
	return matches
}

func ideReadExternal(screen *ideScreen, before, opened ideDiskFile, table, summary bool) ideExternalResult {
	result := ideExternalResult{screen: screen}
	if screen.ctx.Err() != nil {
		return result
	}
	after, err := readIDEDiskFile(before.path, ideFileLimit())
	if err != nil {
		if !sameIDEFileMetadata(before) {
			result.err = err
		}
		return result
	}
	if after.path != before.path {
		result.err = errors.New(uiText("file_now_resolves_to_another_location"))
		return result
	}
	if sameIDEDiskContent(before, after) {
		return result
	}
	return buildIDEExternal(result, before, after, opened, table, summary)
}

func describeIDEDiff(ctx context.Context, before, after ideDiskFile, table bool, parsed *ideTable) *ideExternalChange {
	if sameIDEDiskContent(before, after) {
		return nil
	}
	if !table {
		return diffIDEFiles(before, after)
	}
	diff := &ideExternalChange{before: before, after: after}
	if parsed == nil {
		var err error
		parsed, err = parseIDETable(ctx, after.text)
		if err != nil {
			diff.csvError = err.Error()
			return diff
		}
	}
	if original, err := parseIDETable(ctx, before.text); err == nil {
		diff.csv = diffIDETables(original, parsed)
	} else {
		diff.csvError = err.Error()
	}
	return diff
}

func buildIDEExternal(result ideExternalResult, before, after, opened ideDiskFile, table, summary bool) ideExternalResult {
	ctx := result.screen.ctx
	if table {
		result.table, result.tableErr = parseIDETable(ctx, after.text)
	} else {
		result.buffer, result.err = after.openBuffer(ideFileLimit())
		if result.err == nil {
			result.edit = compactIDEExternalEdit(before, after)
		}
	}
	if sameIDEDiskContent(opened, before) {
		result.change = describeIDEDiff(ctx, before, after, table, result.table)
		result.cumulative = result.change
	} else {
		result.change = &ideExternalChange{before: before, after: after}
		if summary {
			result.change = describeIDEDiff(ctx, before, after, table, result.table)
		}
		result.cumulative = describeIDEDiff(ctx, opened, after, table, result.table)
	}
	return result
}

func compactIDEExternalEdit(before, after ideDiskFile) ideEdit {
	old, new := before.normalized(), after.normalized()
	start := 0
	for start < len(old) && start < len(new) && old[start] == new[start] {
		start++
	}
	for start > 0 && start < len(old) && !utf8.RuneStart(old[start]) {
		start--
	}
	i, j := len(old), len(new)
	for i > start && j > start && old[i-1] == new[j-1] {
		i--
		j--
	}
	for i < len(old) && !utf8.RuneStart(old[i]) {
		i++
		j++
	}
	point := func(text string, at int) idePoint {
		prefix := text[:at]
		return idePoint{strings.Count(prefix, "\n"), utf8.RuneCountInString(prefix[strings.LastIndexByte(prefix, '\n')+1:])}
	}
	return ideEdit{
		start: point(old, start), oldEnd: point(old, i), newEnd: point(new, j),
		old: strings.Clone(old[start:i]), new: strings.Clone(new[start:j]),
		oldNewline: before.lineEnding(), newNewline: after.lineEnding(),
	}
}

func (m *Model) checkIDEChanges(tool *ToolCallItem) tea.Cmd {
	type target struct {
		screen       *ideScreen
		disk, opened ideDiskFile
		table        bool
	}
	var targets []target
	for _, screen := range m.ideScreens {
		if screen.disk.path != "" && !screen.pending {
			targets = append(targets, target{screen, screen.disk, screen.opened, screen.table != nil})
		} else if tool != nil && screen.disk.path != "" {
			screen.refreshAfterSave = true
		}
	}
	if len(targets) == 0 {
		return nil
	}
	if tool != nil {
		tool.checkingIDE = true
	}
	return func() tea.Msg {
		msg := ideExternalMsg{tool: tool}
		for _, target := range targets {
			if result := ideReadExternal(target.screen, target.disk, target.opened, target.table, tool != nil); result.change != nil || result.err != nil {
				msg.results = append(msg.results, result)
			}
		}
		return msg
	}
}

func (m *Model) finishIDEChanges(msg ideExternalMsg) tea.Cmd {
	if msg.tool != nil {
		msg.tool.checkingIDE = false
		msg.tool.cachedFinalOut = ""
	}
	var retry bool
	for _, result := range msg.results {
		s, change := result.screen, result.change
		if !slices.Contains(m.ideScreens, s) {
			continue
		}
		if result.fromSave {
			s.pending = false
			retry = retry || s.refreshAfterSave
			s.refreshAfterSave = false
		} else if s.pending {
			s.refreshAfterSave = true
			continue
		}
		if change != nil && !sameIDEDiskContent(s.disk, change.before) {
			retry = retry || !sameIDEDiskContent(s.disk, change.after)
			continue
		}
		if result.err != nil || result.tableErr != nil {
			s.diskConflict = true
			err := result.err
			if err == nil {
				err = result.tableErr
			}
			s.message = uiText("external_change") + err.Error()
			if change == nil {
				continue
			}
		}
		s.disk = change.after
		s.setIDEDiff(result.cumulative)
		s.showDiff = !s.diffHidden
		s.confirmOverwrite = false
		if s.buffer != nil && (!s.buffer.dirty || s.buffer.newFile && s.buffer.revision == s.buffer.saved) && result.buffer != nil {
			b, updated := s.buffer, result.buffer
			newLast := len(updated.lines) - 1
			updated.hardWrap = b.hardWrap
			updated.row = min(b.row, newLast)
			updated.col = min(b.col, len(updated.lines[updated.row].text))
			updated.undo, updated.redo, updated.historyBytes = b.undo, b.redo, b.historyBytes
			updated.revision, updated.nextRevision = b.revision, b.nextRevision
			edit := result.edit
			edit.before, edit.after = b.cursorState(), updated.cursorState()
			updated.record(edit)
			updated.saved, updated.dirty, updated.newFile = updated.revision, false, false
			s.buffer, s.diskConflict, s.search, s.jump = updated, false, nil, nil
		} else if s.table != nil && s.tableDraft == nil && result.table != nil {
			s.tableUndo = pushIDETableVersion(s.tableUndo, change.before)
			s.tableRedo = nil
			result.table.cursor = s.table.cursor
			result.table.move(result.table.cursor, false)
			s.table = result.table
			s.diskConflict = false
		} else {
			s.diskConflict = true
		}
		s.message = uiText("disk_changed")
		if s.diskConflict {
			s.message += uiText("ide_local_edits_kept")
		}
		if s.showingDiff() {
			s.message += uiText("ide_hide_diff_undo")
		} else if s.change != nil {
			s.message += uiText("ide_show_diff")
		}
		if msg.tool != nil {
			m.addOpenFileSummary(msg.tool, change)
		}
	}
	if retry {
		return m.checkIDEChanges(nil)
	}
	return nil
}

// Preserve the Git summary for other files and prefer the editor's counts
// when the same open file was also reported by Git.
func (m *Model) addOpenFileSummary(tool *ToolCallItem, change *ideExternalChange) {
	workspace := m.orch.Paths.WorkspaceDir()
	if resolved, err := filepath.EvalSymlinks(workspace); err == nil {
		workspace = resolved
	}
	name, err := filepath.Rel(workspace, change.after.path)
	if err != nil || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
		name = change.after.path
	}
	name = filepath.ToSlash(name)
	action := "Modified"
	if !change.before.exists {
		action = "Added"
	} else if !change.after.exists {
		action = "Deleted"
	}
	line := action + " " + strconv.QuoteToGraphic(name)
	if change.csv != nil {
		line += " (" + change.csv.summary() + ")"
	} else if !change.tooManyLines && change.csvError == "" {
		line += fmt.Sprintf(" (+%d / −%d)", change.added, change.removed)
	}
	lines := strings.Split(tool.fileChanges, "\n")
	for i, existing := range lines {
		_, rest, _ := strings.Cut(existing, " ")
		if quoted := strconv.QuoteToGraphic(name); rest == quoted || strings.HasPrefix(rest, quoted+" (") {
			lines[i] = line
			tool.fileChanges = strings.Join(lines, "\n")
			return
		}
	}
	if tool.fileChanges == "" {
		tool.fileChanges = line
	} else {
		tool.fileChanges += "\n" + line
	}
}

func (s *ideScreen) renderDiff(sty Styles, width, rows int) []string {
	diff := s.change
	s.diffOffset = min(s.diffOffset, max(0, len(diff.lines)-max(1, rows)))
	out := make([]string, 0, min(rows, len(diff.lines)))
	added := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.DiffInsertFg))
	removed := lipgloss.NewStyle().Foreground(lipgloss.Color(sty.Palette.DiffDeleteFg))
	for _, line := range diff.lines[s.diffOffset:min(s.diffOffset+rows, len(diff.lines))] {
		raw := line.text
		if len(raw) > width*8 {
			raw = raw[:width*8]
		}
		text := fmt.Sprintf("%4d %c %s", line.number, line.kind, ideDisplayText([]rune(raw)))
		text = TruncateANSI(text, width, "…")
		switch line.kind {
		case '+':
			text = added.Render(text)
		case '-':
			text = removed.Render(text)
		}
		out = append(out, text)
	}
	if len(out) == 0 {
		message := uiText("file_metadata_or_line_endings")
		if diff.tooManyLines {
			message = uiText("file_exceeds_the_iphone_diff")
		}
		out = append(out, sty.DialogHint.Render(message))
	}
	return out
}

func (m *Model) restoreIDETable(redo bool) tea.Cmd {
	s := m.ide
	if s.diskConflict {
		return nil
	}
	history := s.tableUndo
	if redo {
		history = s.tableRedo
	}
	if len(history) == 0 {
		s.message = uiText("no_more_edits")
		return nil
	}
	target, opened := history[len(history)-1], s.opened
	s.pending, s.diffUpdating = true, true
	return func() tea.Msg {
		table, err := parseIDETable(s.ctx, target.text)
		msg := ideTableRestoreMsg{screen: s, table: table, target: target, redo: redo, err: err}
		if err == nil {
			msg.change = describeIDEDiff(s.ctx, opened, target, true, table)
		}
		return msg
	}
}

func pushIDETableVersion(history []ideDiskFile, version ideDiskFile) []ideDiskFile {
	history = append(history, version)
	bytes := 0
	maxBytes, maxVersions := ideCSVByteLimit(), editorLimit(config.EditorCSVUndo)
	start := len(history) - 1
	for ; start >= 0; start-- {
		bytes += len(history[start].text)
		if bytes > maxBytes || len(history)-start > maxVersions {
			break
		}
	}
	return slices.Delete(history, 0, start+1)
}

func (m *Model) refreshIDEUndoDiff() tea.Cmd {
	s := m.ide
	if s.diskConflict {
		return nil
	}
	opened, current, buffer := s.opened, s.disk, s.buffer
	s.pending, s.diffUpdating = true, true
	return func() tea.Msg {
		current.text, current.exists = buffer.fileText(), true
		return ideUndoDiffMsg{screen: s, change: describeIDEDiff(s.ctx, opened, current, false, nil)}
	}
}

func sameIDEFileMetadata(disk ideDiskFile) bool {
	if disk.path == "" {
		return true
	}
	info, err := os.Stat(disk.path)
	return err == nil && disk.exists && info.Size() == int64(len(disk.text)) && info.ModTime() == disk.mod
}

func sameIDEDiskContent(a, b ideDiskFile) bool {
	return a.path == b.path && a.exists == b.exists && a.perm == b.perm && a.text == b.text
}

func (s *ideScreen) diffKey(key string, width, rows int, borders bool) {
	switch key {
	case "up":
		s.diffOffset--
	case "down":
		s.diffOffset++
	case "pgup", "pgdown":
		step, start := 1, s.diffOffset
		if key == "pgup" {
			step, start = -1, start-1
		}
		distance := rows
		if change := s.change.csv; change != nil {
			distance = change.pageLength(start, step, s.csvDiffPage(width, rows, borders))
		}
		s.diffOffset += step * max(1, distance)
	case "left":
		if s.change.csv != nil {
			s.diffColumn--
		}
	case "right":
		if s.change.csv != nil {
			s.diffColumn++
		}
	case "home":
		s.diffOffset, s.diffColumn = 0, 0
	case "end":
		s.diffOffset = len(s.change.lines)
		if s.change.csv != nil {
			s.diffOffset = len(s.change.csv.rows)
		}
	}
	s.diffOffset, s.diffColumn = max(0, s.diffOffset), max(0, s.diffColumn)
}
