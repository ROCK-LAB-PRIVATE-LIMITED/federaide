package tui

import (
	"fmt"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
)

type ideSearch struct {
	input, replacement textarea.Model
	replacing          bool
	query              string
	match              *ideRange
}

type ideSearchMsg struct {
	screen  *ideScreen
	match   *ideRange
	wrapped bool
}

func (s *ideSearch) activeInput() *textarea.Model {
	if s.replacing {
		return &s.replacement
	}
	return &s.input
}

func (m *Model) openIDESearch() tea.Cmd {
	newField := func(prompt, placeholder string) textarea.Model {
		input := textarea.New()
		input.Prompt = prompt
		input.Placeholder = placeholder
		input.ShowLineNumbers = false
		input.CharLimit = editorLimit(config.EditorInput)
		input.SetHeight(2)
		input.SetWidth(max(1, m.width-1))
		return input
	}
	m.ide.search = &ideSearch{
		input:       newField(uiText("find"), uiText("find_text_across_lines")),
		replacement: newField(uiText("replace"), uiText("replacement_text")),
	}
	return m.ide.search.input.Focus()
}

func (m *Model) handleIDESearchKey(key tea.KeyMsg) tea.Cmd {
	screen := m.ide
	search := screen.search
	switch key.Type {
	case tea.KeyEsc:
		if search.match != nil {
			screen.buffer.anchor, screen.buffer.marked = search.match.end, true
		}
		screen.search, screen.message = nil, ""
		return nil
	case tea.KeyTab, tea.KeyShiftTab:
		search.activeInput().Blur()
		search.replacing = !search.replacing
		screen.message = ""
		return search.activeInput().Focus()
	case tea.KeyCtrlT:
		m.idePreferences.MatchCase = !m.idePreferences.MatchCase
		search.match = nil
		screen.message = ""
		return m.saveIDEPreferences()
	case tea.KeyCtrlR:
		if search.match == nil || search.query != search.input.Value() {
			screen.message = uiText("find_a_match_before_replacing")
			return nil
		}
		match := search.match
		if !screen.buffer.replace(match.start, match.end, cleanIDEInsert(search.replacement.Value()), nil) {
			screen.message = uiText("replacement_exceeds_the_buffer_limit")
			return nil
		}
		search.match = nil
		screen.buffer.manualScroll = false
		screen.message = uiText("replaced_match")
		return nil
	case tea.KeyCtrlF, tea.KeyCtrlN, tea.KeyCtrlP:
		query := search.input.Value()
		if query == "" {
			screen.message = uiText("enter_text_to_find")
			return nil
		}
		next := search.match != nil && search.query == query
		previous := key.Type == tea.KeyCtrlP
		search.query = query
		matchCase := m.idePreferences.MatchCase
		screen.pending, screen.message = true, uiText("searching")
		return func() tea.Msg {
			match, wrapped := screen.buffer.find(query, next, previous, matchCase)
			return ideSearchMsg{screen: screen, match: match, wrapped: wrapped}
		}
	}
	screen.message = ""
	var cmd tea.Cmd
	active := search.activeInput()
	*active, cmd = active.Update(key)
	if search.input.Value() != search.query {
		search.match = nil
	}
	return cmd
}

func (b *ideBuffer) find(needle string, next, previous, matchCase bool) (*ideRange, bool) {
	var text strings.Builder
	text.Grow(b.byteCount)
	origin := 0
	for row := range b.lines {
		line := b.lines[row].text
		if row != 0 {
			text.WriteByte('\n')
		}
		if matchCase {
			if row == b.row {
				origin = text.Len() + len(string(line[:b.col]))
			}
			text.WriteString(string(line))
		} else {
			for col, r := range line {
				if row == b.row && col == b.col {
					origin = text.Len()
				}
				text.WriteRune(foldIDERune(r))
				if col > 0 && col%4096 == 0 {
					runtime.Gosched()
				}
			}
			if row == b.row && b.col == len(line) {
				origin = text.Len()
			}
		}
		if row%128 == 0 {
			runtime.Gosched()
		}
	}
	doc := text.String()
	if !matchCase {
		needle = strings.Map(foldIDERune, needle)
	}
	var offset int
	var wrapped bool
	if previous {
		offset = strings.LastIndex(doc[:min(len(doc), origin+len(needle)-1)], needle)
		if offset < 0 {
			offset = strings.LastIndex(doc, needle)
			wrapped = true
		}
	} else {
		if next {
			origin = min(len(doc), origin+1)
		}
		offset = strings.Index(doc[origin:], needle)
		if offset < 0 {
			offset = strings.Index(doc, needle)
			wrapped = true
		} else {
			offset += origin
		}
	}
	if offset < 0 {
		return nil, false
	}
	row := strings.Count(doc[:offset], "\n")
	columnStart := strings.LastIndexByte(doc[:offset], '\n') + 1
	start := idePoint{row, utf8.RuneCountInString(doc[columnStart:offset])}
	end := start
	end.row += strings.Count(needle, "\n")
	if end.row == start.row {
		end.col += utf8.RuneCountInString(needle)
	} else {
		end.col = utf8.RuneCountInString(needle[strings.LastIndexByte(needle, '\n')+1:])
	}
	return &ideRange{start: start, end: end}, wrapped
}

// Choose one representative of each Unicode simple-fold group. Folding
// preserves rune positions even when the UTF-8 byte lengths differ.
func foldIDERune(r rune) rune {
	if r <= unicode.MaxASCII {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}
	fold := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		fold = min(fold, next)
	}
	return fold
}

func (m *Model) finishIDESearch(msg ideSearchMsg) {
	screen := msg.screen
	screen.pending = false
	screen.search.match = msg.match
	if msg.match == nil {
		screen.message = uiText("no_match")
		return
	}
	pos := msg.match.start
	screen.buffer.manualScroll = false
	screen.buffer.row, screen.buffer.col = pos.row, pos.col
	screen.message = fmt.Sprintf(uiText("match_at_line_d_column"), pos.row+1, pos.col+1)
	if msg.wrapped {
		screen.message += uiText("search_wrapped")
	}
}
