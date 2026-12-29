package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
)

const ideTabWidth = 4

type ideLine struct {
	text                               []rune
	width                              int
	spans                              []ideSpan
	window                             ideSpan
	windowLeft, windowWidth, windowPad int
	windowVisible                      bool
}

type ideSpan struct {
	start, end       int
	highlight, theme string
}

type idePosition struct{ line, part int }
type idePoint struct{ row, col int }

type ideRange struct{ start, end idePoint }

type ideCursor struct {
	point, anchor idePoint
	marked        bool
}

type ideEdit struct {
	start, oldEnd, newEnd  idePoint
	before, after          ideCursor
	oldNewline, newNewline string
	old, new               string
	from, to               uint64
}

type ideMarkdownPreview struct {
	viewport.Model
	theme    string
	revision uint64
}

func (b *ideBuffer) isMarkdown() bool {
	switch strings.ToLower(filepath.Ext(b.path)) {
	case ".md", ".markdown", ".mdown", ".mkd":
		return true
	}
	return false
}

type ideBuffer struct {
	preview                       *ideMarkdownPreview
	path                          string
	perm                          os.FileMode
	newline                       string
	lines                         []ideLine
	row, col                      int
	anchor                        idePoint
	marked                        bool
	top                           idePosition
	left                          int
	manualScroll                  bool
	hardWrap                      bool
	dirty                         bool
	byteCount                     int
	limit                         int
	undo, redo                    []ideEdit
	historyBytes                  int
	revision, saved, nextRevision uint64
	newFile                       bool
}

type ideDiskFile struct {
	path, text string
	perm       os.FileMode
	mod        time.Time
	exists     bool
}

func ideFileLimit() int { return editorLimit(config.EditorFile) }

// A CSV selection or history can take twice the on-disk size.
func ideCSVByteLimit() int {
	size := ideFileLimit()
	if size > math.MaxInt/2 {
		return math.MaxInt
	}
	return size * 2
}

func readIDEDiskFile(path string, limit int) (ideDiskFile, error) {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	} else if !os.IsNotExist(err) {
		return ideDiskFile{}, err
	}
	disk := ideDiskFile{path: filepath.Clean(path), perm: 0o644}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return ideDiskFile{}, errors.New(uiText("cannot_edit_a_broken_symlink"))
		}
		// Keep the same path on the first and subsequent saves under a
		// symlinked workspace (including /var on macOS).
		if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
			disk.path = filepath.Join(parent, filepath.Base(path))
		}
		return disk, nil
	}
	if err != nil {
		return ideDiskFile{}, err
	}
	if !info.Mode().IsRegular() {
		return ideDiskFile{}, errors.New(uiText("open_a_regular_text_file"))
	}
	if info.Size() > int64(limit) {
		return ideDiskFile{}, fmt.Errorf(uiText("file_exceeds_the_editor_s_d_kib"), limit/1024)
	}
	f, err := os.Open(path)
	if err != nil {
		return ideDiskFile{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, min(int64(limit), math.MaxInt64-1)+1))
	if err != nil {
		return ideDiskFile{}, err
	}
	if len(data) > limit {
		return ideDiskFile{}, fmt.Errorf(uiText("file_exceeds_the_editor_s_d_kib"), limit/1024)
	}
	latest, err := os.Stat(path)
	if err != nil || !os.SameFile(info, latest) || latest.Size() != int64(len(data)) || !latest.ModTime().Equal(info.ModTime()) {
		return ideDiskFile{}, errors.New(uiText("file_changed_while_it_was_being_read"))
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return ideDiskFile{}, errors.New(uiText("file_is_not_utf_8_text"))
	}
	disk.exists, disk.perm, disk.text, disk.mod = true, info.Mode().Perm(), string(data), info.ModTime()
	return disk, nil
}

func (disk ideDiskFile) openBuffer(limit int) (*ideBuffer, error) {
	if lines := editorLimit(config.EditorLines); lines != math.MaxInt && strings.Count(disk.text, "\n") >= lines {
		return nil, fmt.Errorf(uiText("ide_limit_lines_exceeded"), lines)
	}
	buffer := &ideBuffer{path: disk.path, perm: disk.perm, newline: disk.lineEnding(), limit: limit}
	buffer.dirty, buffer.newFile = !disk.exists, !disk.exists
	buffer.byteCount = len(disk.text)
	for line := range strings.SplitSeq(disk.normalized(), "\n") {
		buffer.lines = append(buffer.lines, ideLine{text: []rune(line)})
	}
	return buffer, nil
}

func (disk ideDiskFile) normalized() string {
	return strings.ReplaceAll(disk.text, "\r\n", "\n")
}

func (disk ideDiskFile) lineEnding() string {
	if strings.Contains(disk.text, "\r\n") && !strings.ContainsRune(strings.ReplaceAll(disk.text, "\r\n", ""), '\n') {
		return "\r\n"
	}
	return "\n"
}

func (b *ideBuffer) fileText() string {
	var text strings.Builder
	for i := range b.lines {
		if i != 0 {
			text.WriteString(b.newline)
		}
		for _, r := range b.lines[i].text {
			text.WriteRune(r)
		}
	}
	return text.String()
}

func ideRuneWidth(r rune) int {
	switch {
	case r == '\t':
		return ideTabWidth
	case r >= ' ' && r <= '~':
		return 1
	case unicode.IsControl(r):
		return 1
	default:
		return ansi.StringWidth(string(r))
	}
}

func ideDisplayText(text []rune) string {
	var out strings.Builder
	for _, r := range text {
		switch {
		case r == '\t':
			out.WriteString("    ")
		case unicode.IsControl(r):
			out.WriteRune('�')
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

func (line *ideLine) wrap(width int) []ideSpan {
	if line.width == width && line.spans != nil {
		return line.spans
	}
	line.width = width
	line.spans = line.spans[:0]
	if width == 0 {
		line.spans = append(line.spans, ideSpan{end: len(line.text)})
		return line.spans
	}
	start, cells := 0, 0
	for i, r := range line.text {
		w := ideRuneWidth(r)
		if i > start && cells+w > width && w > 0 {
			line.spans = append(line.spans, ideSpan{start: start, end: i})
			start, cells = i, 0
		}
		cells += w
	}
	line.spans = append(line.spans, ideSpan{start: start, end: len(line.text)})
	return line.spans
}

func (b *ideBuffer) gutterWidth() int {
	return len(fmt.Sprint(len(b.lines))) + 3
}

func (b *ideBuffer) layoutWidth(width int) int {
	if b.hardWrap {
		return 0
	}
	return width
}

func (b *ideBuffer) viewTop(width int) idePosition {
	top := b.top
	top.line = min(top.line, len(b.lines)-1)
	top.part = min(top.part, len(b.lines[top.line].wrap(b.layoutWidth(width)))-1)
	return top
}

func (b *ideBuffer) viewSpan(pos idePosition, width int) (*ideSpan, int, bool) {
	line := &b.lines[pos.line]
	if !b.hardWrap {
		return &line.wrap(width)[pos.part], 0, true
	}
	if line.windowLeft != b.left || line.windowWidth != width {
		line.window, line.windowPad, line.windowVisible = ideHorizontalWindow(line.text, b.left, width)
		line.windowLeft, line.windowWidth = b.left, width
	}
	return &line.window, line.windowPad, line.windowVisible
}

func (b *ideBuffer) cursor(width int) idePosition {
	spans := b.lines[b.row].wrap(b.layoutWidth(width))
	part := 0
	for part+1 < len(spans) && spans[part].end <= b.col {
		part++
	}
	return idePosition{b.row, part}
}

func (b *ideBuffer) next(pos idePosition, width int) (idePosition, bool) {
	if pos.part+1 < len(b.lines[pos.line].wrap(b.layoutWidth(width))) {
		return idePosition{pos.line, pos.part + 1}, true
	}
	if pos.line+1 < len(b.lines) {
		return idePosition{pos.line + 1, 0}, true
	}
	return pos, false
}

func (b *ideBuffer) previous(pos idePosition, width int) (idePosition, bool) {
	if pos.part > 0 {
		return idePosition{pos.line, pos.part - 1}, true
	}
	if pos.line > 0 {
		return idePosition{pos.line - 1, len(b.lines[pos.line-1].wrap(b.layoutWidth(width))) - 1}, true
	}
	return pos, false
}

func (b *ideBuffer) moveVertical(delta, width int) {
	pos := b.cursor(width)
	column := b.col - b.lines[pos.line].wrap(b.layoutWidth(width))[pos.part].start
	for i := 0; i < max(delta, -delta); i++ {
		if delta < 0 {
			pos, _ = b.previous(pos, width)
		} else {
			pos, _ = b.next(pos, width)
		}
	}
	spans := b.lines[pos.line].wrap(b.layoutWidth(width))
	span := spans[pos.part]
	end := span.end
	if pos.part < len(spans)-1 {
		end--
	}
	b.row, b.col = pos.line, min(span.start+column, end)
}

func (b *ideBuffer) moveHorizontal(delta int) {
	b.col += delta
	if b.col < 0 {
		b.col = 0
		if b.row > 0 {
			b.row--
			b.col = len(b.lines[b.row].text)
		}
	} else if b.col > len(b.lines[b.row].text) {
		b.col--
		if b.row+1 < len(b.lines) {
			b.row++
			b.col = 0
		}
	}
}

func (b *ideBuffer) insert(text string, wrapWidth int, typed bool) bool {
	text = cleanIDEInsert(text)
	at := b.point()
	if selection := b.selection(); selection != nil {
		return b.replace(selection.start, selection.end, text, nil)
	}
	line := b.lines[b.row].text
	if typed && b.hardWrap && b.col == len(line) && !strings.ContainsRune(text, '\n') {
		spans := b.lines[b.row].wrap(wrapWidth)
		var wrapped strings.Builder
		cells := 0
		for _, r := range line[spans[len(spans)-1].start:] {
			cells += ideRuneWidth(r)
		}
		for _, r := range text {
			width := ideRuneWidth(r)
			if cells > 0 && cells+width > wrapWidth && width > 0 {
				wrapped.WriteByte('\n')
				cells = 0
			}
			wrapped.WriteRune(r)
			cells += width
		}
		text = wrapped.String()
	}
	return b.replace(at, at, text, nil)
}

func cleanIDEInsert(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\n' {
			return -1
		}
		return r
	}, text)
}

func (b *ideBuffer) replace(start, end idePoint, text string, after *ideCursor) bool {
	if lines := editorLimit(config.EditorLines); lines != math.MaxInt && strings.Count(text, "\n") > lines-(len(b.lines)-(end.row-start.row)) {
		return false
	}
	old := b.textRange(start, end)
	if b.serializedLen(text) > b.limit-(b.byteCount-b.serializedLen(old)) {
		return false
	}
	before := b.cursorState()
	if start != end {
		b.remove(start, end, old)
	}
	b.row, b.col = start.row, start.col
	if text != "" {
		b.insertAtCursor(text)
	}
	newEnd := b.point()
	b.marked = false
	if after != nil {
		b.restoreCursor(*after)
	}
	if old != text {
		b.record(ideEdit{start: start, oldEnd: end, newEnd: newEnd, before: before, after: b.cursorState(), old: old, new: text})
	}
	return true
}

func (b *ideBuffer) serializedLen(text string) int {
	return len(text) + (len(b.newline)-1)*strings.Count(text, "\n")
}

// insertAtCursor and remove are also used by history without reapplying
// input cleanup or wrap rules.
func (b *ideBuffer) insertAtCursor(text string) {
	line := b.lines[b.row].text
	parts := strings.Split(text, "\n")
	tail := slices.Clone(line[b.col:])
	first := ideLine{text: append(line[:b.col], []rune(parts[0])...)}
	b.lines[b.row] = first
	b.col = len(first.text)
	if len(parts) > 1 {
		added := make([]ideLine, 0, len(parts)-1)
		for _, value := range parts[1:] {
			added = append(added, ideLine{text: []rune(value)})
		}
		b.lines = slices.Insert(b.lines, b.row+1, added...)
		b.row += len(added)
		b.col = len(b.lines[b.row].text)
	}
	b.lines[b.row].text = append(b.lines[b.row].text, tail...)
	b.byteCount += len(text) + (len(b.newline)-1)*(len(parts)-1)
}

func (b *ideBuffer) remove(start, end idePoint, text string) {
	line := b.lines[start.row].text
	if start.row == end.row {
		line = slices.Delete(line, start.col, end.col)
	} else {
		line = append(line[:start.col], b.lines[end.row].text[end.col:]...)
		b.lines = slices.Delete(b.lines, start.row+1, end.row+1)
	}
	b.lines[start.row] = ideLine{text: line}
	b.row, b.col = start.row, start.col
	b.byteCount -= len(text) + (len(b.newline)-1)*(end.row-start.row)
}

func (b *ideBuffer) deleteAtCursor(backward bool) {
	if selection := b.selection(); selection != nil {
		b.replace(selection.start, selection.end, "", nil)
		return
	}
	start, end := b.point(), b.point()
	delta := 1
	if backward {
		delta = -1
	}
	b.moveHorizontal(delta)
	if backward {
		start = b.point()
		b.row, b.col = end.row, end.col
	} else {
		end = b.point()
		b.row, b.col = start.row, start.col
	}
	if start != end {
		b.replace(start, end, "", nil)
	}
}

func (edit ideEdit) bytes() int { return len(edit.old) + len(edit.new) }

func (b *ideBuffer) record(edit ideEdit) {
	for _, e := range b.redo {
		b.historyBytes -= e.bytes()
	}
	b.redo = nil
	b.nextRevision++
	edit.from, edit.to = b.revision, b.nextRevision
	b.revision = edit.to
	b.dirty = true
	b.undo = append(b.undo, edit)
	b.historyBytes += edit.bytes()
	// Keep the newest transaction and bound older history by the buffer limit.
	maxUndo := editorLimit(config.EditorUndo)
	for len(b.undo) > 1 && (len(b.undo) > maxUndo || b.historyBytes > b.limit) {
		b.historyBytes -= b.undo[0].bytes()
		b.undo[0] = ideEdit{}
		b.undo = b.undo[1:]
	}
}

func (b *ideBuffer) applyHistory(redo bool) bool {
	from, to := &b.undo, &b.redo
	if redo {
		from, to = to, from
	}
	if len(*from) == 0 {
		return false
	}
	i := len(*from) - 1
	edit := (*from)[i]
	(*from)[i] = ideEdit{}
	*from = (*from)[:i]
	*to = append(*to, edit)
	end, removed, inserted, cursor, revision := edit.newEnd, edit.new, edit.old, edit.before, edit.from
	if redo {
		end, removed, inserted, cursor, revision = edit.oldEnd, edit.old, edit.new, edit.after, edit.to
	}
	if edit.start != end {
		b.remove(edit.start, end, removed)
	}
	b.row, b.col = edit.start.row, edit.start.col
	if inserted != "" {
		b.insertAtCursor(inserted)
	}
	b.restoreCursor(cursor)
	newline := edit.oldNewline
	if redo {
		newline = edit.newNewline
	}
	if newline != "" && newline != b.newline {
		b.byteCount += (len(newline) - len(b.newline)) * (len(b.lines) - 1)
		b.newline = newline
	}
	b.revision = revision
	b.dirty = b.newFile || b.revision != b.saved
	return true
}

// Tokenize once across wrap boundaries, but cache styled text only for visible rows.
func (line *ideLine) highlightRows(sty Styles, lang string, spans []ideSpan) {
	var row strings.Builder
	offset := 0
	start := len(ideDisplayText(line.text[:spans[0].start]))
	end := start + len(ideDisplayText(line.text[spans[0].start:spans[0].end]))
	styleCodeTokens(sty, ideDisplayText(line.text), lang, func(style lipgloss.Style, token string) {
		next := offset + len(token)
		for len(spans) > 0 && next > start {
			row.WriteString(style.Render(token[max(start-offset, 0) : min(next, end)-offset]))
			if next < end {
				break
			}
			spans[0].highlight, spans[0].theme = row.String(), sty.ThemeName
			row.Reset()
			spans = spans[1:]
			if len(spans) == 0 {
				break
			}
			start = end
			end += len(ideDisplayText(line.text[spans[0].start:spans[0].end]))
		}
		offset = next
	})
}

func (b *ideBuffer) render(sty Styles, width, rows int, match *ideRange) []string {
	gutterWidth := b.gutterWidth()
	width = max(1, width-gutterWidth)
	caret := b.cursor(width)
	b.top = b.viewTop(width)
	if !b.manualScroll {
		b.followCaret(caret, width, rows)
	}

	out := make([]string, 0, rows)
	cursorStyle := lipgloss.NewStyle().Reverse(true)
	for pos := b.top; len(out) < rows; {
		line := &b.lines[pos.line]
		span, padding, visible := b.viewSpan(pos, width)
		if (span.highlight == "" || span.theme != sty.ThemeName) && span.start < span.end {
			lang := filepath.Ext(b.path)
			if b.hardWrap || len(line.spans) == 1 {
				span.theme = sty.ThemeName
				span.highlight = highlightCodeLine(sty, ideDisplayText(line.text[span.start:span.end]), false, lang)
			} else {
				line.highlightRows(sty, lang, line.spans[pos.part:min(len(line.spans), pos.part+rows-len(out))])
			}
		}
		text := strings.Repeat(" ", padding) + span.highlight
		text = b.withIndentGuides(sty, pos, span, width, text)
		if match != nil && pos.line >= match.start.row && pos.line <= match.end.row {
			start, end := span.start, span.end
			if pos.line == match.start.row {
				start = max(start, match.start.col)
			}
			if pos.line == match.end.row {
				end = min(end, match.end.col)
			}
			if start < end {
				x := padding + ansi.StringWidth(ideDisplayText(line.text[span.start:start]))
				marked := ideDisplayText(line.text[start:end])
				text = ansi.Cut(text, 0, x) + cursorStyle.Render(marked) + ansi.Cut(text, x+ansi.StringWidth(marked), width)
			}
			if pos.line < match.end.row && visible && span.end == len(line.text) && ansi.StringWidth(text) < width {
				text += cursorStyle.Render(" ")
			}
		} else if pos == caret && visible && b.col >= span.start && b.col <= span.end &&
			(!b.hardWrap || b.col < span.end || span.end == len(line.text)) {
			x := padding + ansi.StringWidth(ideDisplayText(line.text[span.start:b.col]))
			if b.col < span.end {
				cursorText := ideDisplayText(line.text[b.col : b.col+1])
				text = ansi.Cut(text, 0, x) + cursorStyle.Render(cursorText) +
					ansi.Cut(text, x+ideRuneWidth(line.text[b.col]), width)
			} else if x >= width {
				if !b.hardWrap {
					text = ansi.Cut(text, 0, width-1) + cursorStyle.Render(" ")
				}
			} else {
				text = ansi.Cut(text, 0, x) + cursorStyle.Render(" ") + ansi.Cut(text, x+1, width)
			}
		}
		number := strings.Repeat(" ", gutterWidth-3)
		if pos.part == 0 {
			number = fmt.Sprintf("%*d", gutterWidth-3, pos.line+1)
		}
		out = append(out, sty.DialogHint.Render(number+" │ ")+text)
		var more bool
		pos, more = b.next(pos, width)
		if !more {
			break
		}
	}
	return out
}
