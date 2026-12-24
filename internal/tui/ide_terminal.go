package tui

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/tools"
)

type ideTerminal struct {
	process             *tools.InteractivePTY
	mu                  sync.Mutex
	current             []rune
	column              int
	lines               []string
	lineLimit, rowLimit int
	tickScheduled       bool
	count               int
	first               int
	input               chan []byte
	done                chan struct{}
	finished            bool
	applicationCursor   bool
	bracketedPaste      bool
	err                 error
}

func startIDETerminal(ctx context.Context, path, team string, width, height int) (*ideTerminal, error) {
	shell, powershell, err := ideShell()
	if err != nil {
		return nil, err
	}
	command, temp, env, err := ideRunCommand(path, team, powershell)
	if err != nil {
		return nil, err
	}
	if powershell {
		// Start the file before PowerShell reads interactive keystrokes.
		// EncodedCommand takes a UTF-16LE command string.
		var encoded []byte
		for _, unit := range utf16.Encode([]rune(command)) {
			encoded = binary.LittleEndian.AppendUint16(encoded, unit)
		}
		shell = append(shell, "-NoExit", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	}
	proc, err := tools.StartInteractivePTY(shell, env, filepath.Dir(path), team, width, height)
	if err != nil {
		if temp != "" {
			_ = os.RemoveAll(temp)
		}
		return nil, fmt.Errorf(uiText("ide_execution_start_failed"), err)
	}
	rows, columns := editorLimit(config.EditorTerminalRows), editorLimit(config.EditorTerminalColumns)
	t := &ideTerminal{rowLimit: rows, lineLimit: columns, process: proc, input: make(chan []byte, 32), done: make(chan struct{})}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		parser := ansi.NewParser()
		parser.SetParamsSize(16)
		parser.SetDataSize(256)
		parser.SetHandler(ansi.Handler{Print: t.print, Execute: t.control, HandleCsi: t.csi})
		buffer := make([]byte, 4096)
		for {
			n, err := proc.Read(buffer)
			if n > 0 {
				t.mu.Lock()
				parser.Parse(buffer[:n])
				t.mu.Unlock()
				if iphoneMode.Load() {
					runtime.Gosched()
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		// Let the shell run the file as a foreground job and keep its prompt
		// available when that job exits.
		if !powershell {
			if _, err := proc.Write([]byte(command + "\r")); err != nil {
				return
			}
		}
		for {
			select {
			case data := <-t.input:
				_, _ = proc.Write(data)
			case <-t.done:
				return
			}
		}
	}()
	go func() {
		err := proc.Wait()
		select {
		case <-readDone:
		case <-time.After(150 * time.Millisecond):
		}
		_ = proc.Close()
		<-readDone
		if temp != "" {
			_ = os.RemoveAll(temp)
		}
		t.mu.Lock()
		t.finished, t.err = true, err
		t.mu.Unlock()
		close(t.done)
	}()
	go func() {
		select {
		case <-ctx.Done():
			select {
			case <-t.done:
			default:
				proc.Stop()
			}
		case <-t.done:
		}
	}()
	return t, nil
}

func (t *ideTerminal) print(r rune) {
	if t.column >= t.lineLimit {
		t.control('\n')
	}
	for len(t.current) <= t.column {
		t.current = append(t.current, ' ')
	}
	t.current[t.column] = r
	t.column++
}

func (t *ideTerminal) control(ch byte) {
	switch ch {
	case '\r':
		t.column = 0
	case '\n':
		// Grow on demand: an unlimited scrollback must never preallocate MaxInt rows.
		if t.count < t.rowLimit {
			t.lines = append(t.lines, string(t.current))
			t.count++
		} else if t.rowLimit > 0 {
			t.lines[t.first] = string(t.current)
			t.first = (t.first + 1) % len(t.lines)
		}
		t.current = t.current[:0]
		t.column = 0
	case '\b':
		t.column = max(0, t.column-1)
	case '\t':
		spaces := ideTabWidth - t.column%ideTabWidth
		for i := 0; i < spaces; i++ {
			t.print(' ')
		}
	}
}

func (t *ideTerminal) csi(cmd ansi.Cmd, params ansi.Params) {
	value, _, _ := params.Param(0, 1)
	switch cmd.Final() {
	case 'h', 'l':
		if cmd.Prefix() == '?' {
			for i := 0; i < len(params); i++ {
				mode, _, _ := params.Param(i, 0)
				switch mode {
				case 1:
					t.applicationCursor = cmd.Final() == 'h'
				case 2004:
					t.bracketedPaste = cmd.Final() == 'h'
				}
			}
		}
	case 'K':
		mode, _, _ := params.Param(0, 0)
		if mode == 0 {
			t.current = t.current[:min(t.column, len(t.current))]
		} else if mode == 2 {
			t.current = t.current[:0]
		}
	case 'C':
		t.column = min(t.lineLimit-1, t.column+min(value, 2048))
	case 'D':
		t.column = max(0, t.column-value)
	case 'G':
		t.column = min(t.lineLimit-1, max(0, value-1))
	}
}

func (t *ideTerminal) status() (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.finished, t.err
}

func (t *ideTerminal) output(width, height, offset int) ([]string, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var rows []string
	for i := t.count; i >= 0 && len(rows) < height+offset; i-- {
		var line string
		if i == t.count {
			line = string(t.current)
			if !t.finished {
				pos := min(t.column, len(t.current))
				cursor, tail := " ", ""
				if pos < len(t.current) {
					cursor, tail = string(t.current[pos]), string(t.current[pos+1:])
				}
				line = string(t.current[:pos]) + "\x1b[7m" + cursor + "\x1b[27m" + tail
			}
		} else {
			line = t.lines[(t.first+i)%len(t.lines)]
		}
		wrapped := strings.Split(ansi.Hardwrap(line, width, true), "\n")
		for j := len(wrapped) - 1; j >= 0 && len(rows) < height+offset; j-- {
			rows = append(rows, wrapped[j])
		}
	}
	offset = min(offset, max(0, len(rows)-height))
	rows = rows[offset:]
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, offset
}

func (t *ideTerminal) keyBytes(key tea.KeyMsg) []byte {
	t.mu.Lock()
	applicationCursor, bracketedPaste := t.applicationCursor, t.bracketedPaste
	t.mu.Unlock()
	var seq string
	if key.Paste || key.Type == tea.KeyRunes || key.Type == tea.KeySpace {
		seq = string(key.Runes)
		if key.Type == tea.KeySpace && seq == "" {
			seq = " "
		}
		if key.Paste {
			seq = strings.ReplaceAll(seq, "\r\n", "\n")
			if bracketedPaste {
				return []byte("\x1b[200~" + seq + "\x1b[201~")
			}
			seq = strings.ReplaceAll(seq, "\n", "\r")
		}
	} else if key.Type >= 0 && key.Type < 32 {
		seq = string(rune(key.Type))
	} else {
		switch key.Type {
		case tea.KeyBackspace:
			seq = "\x7f"
		case tea.KeyUp, tea.KeyDown, tea.KeyRight, tea.KeyLeft, tea.KeyHome, tea.KeyEnd:
			final := map[tea.KeyType]string{tea.KeyUp: "A", tea.KeyDown: "B", tea.KeyRight: "C", tea.KeyLeft: "D", tea.KeyHome: "H", tea.KeyEnd: "F"}[key.Type]
			if applicationCursor {
				seq = "\x1bO" + final
			} else {
				seq = "\x1b[" + final
			}
		case tea.KeyShiftTab:
			seq = "\x1b[Z"
		case tea.KeyDelete:
			seq = "\x1b[3~"
		case tea.KeyInsert:
			seq = "\x1b[2~"
		case tea.KeyPgUp:
			seq = "\x1b[5~"
		case tea.KeyPgDown:
			seq = "\x1b[6~"
		}
	}
	if key.Alt && seq != "" && !key.Paste {
		seq = "\x1b" + seq
	}
	return []byte(seq)
}
