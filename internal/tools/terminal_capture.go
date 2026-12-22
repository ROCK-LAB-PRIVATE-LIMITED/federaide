package tools

import (
	"bytes"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/i18n"
)

// Keep both ends of a tool terminal in memory. Live readers use absolute
// offsets so discarding older bytes never invalidates a cursor or prompt.
const terminalCaptureHalf = 64 * 1024
const terminalLiveBytes = 8 * 1024

type terminalCapture struct {
	head, tail []byte
	next       int
	length     int64
	binary     bool
	pending    []byte
}

func (c *terminalCapture) append(data []byte) {
	head := min(len(data), terminalCaptureHalf-len(c.head))
	c.length += int64(len(data))
	c.head = append(c.head, data[:head]...)
	data = data[head:]
	if len(data) >= terminalCaptureHalf {
		c.tail = append(c.tail[:0], data[len(data)-terminalCaptureHalf:]...)
		c.next = 0
		return
	}
	if len(c.tail) < terminalCaptureHalf {
		n := min(len(data), terminalCaptureHalf-len(c.tail))
		c.tail = append(c.tail, data[:n]...)
		data = data[n:]
	}
	if len(data) != 0 {
		n := copy(c.tail[c.next:], data)
		copy(c.tail, data[n:])
		c.next = (c.next + len(data)) % terminalCaptureHalf
	}
}

func (c *terminalCapture) ingest(data []byte, done bool) {
	if len(c.pending) != 0 {
		data = append(c.pending, data...)
		c.pending = nil
	}
	if !done {
		end := completeUTF8Prefix(data)
		c.pending = bytes.Clone(data[end:])
		data = data[:end]
	}
	if len(data) == 0 {
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		if !c.binary {
			c.append([]byte("\n" + i18n.T("terminal_binary_omitted", "[Binary terminal output omitted.]") + "\n"))
		}
		c.binary = true
		return
	}
	c.binary = false
	c.append(data)
}

// completeUTF8Prefix leaves an incomplete final character for the next read.
func completeUTF8Prefix(data []byte) int {
	for i := len(data) - 1; i >= max(0, len(data)-utf8.UTFMax+1); i-- {
		if utf8.RuneStart(data[i]) {
			if !utf8.FullRune(data[i:]) {
				return i
			}
			break
		}
	}
	return len(data)
}

func (c *terminalCapture) tailStart() int64 {
	return c.length - int64(len(c.tail))
}

func (c *terminalCapture) copyTailFrom(start int64) []byte {
	skip := int(max(0, start-c.tailStart()))
	if skip >= len(c.tail) {
		return nil
	}
	first := c.tail[c.next:]
	if skip >= len(first) {
		return bytes.Clone(c.tail[skip-len(first) : c.next])
	}
	out := make([]byte, 0, len(c.tail)-skip)
	out = append(out, first[skip:]...)
	return append(out, c.tail[:c.next]...)
}

type terminalExcerpt struct {
	head, tail []byte
	hasGap     bool
}

func (c *terminalCapture) excerptFrom(start int64) terminalExcerpt {
	var excerpt terminalExcerpt
	if start < int64(len(c.head)) {
		excerpt.head = bytes.Clone(c.head[start:])
	}
	excerpt.hasGap = max(start, int64(len(c.head))) < c.tailStart()
	excerpt.tail = c.copyTailFrom(start)
	return excerpt
}

func (excerpt terminalExcerpt) text() string {
	if excerpt.hasGap {
		// A clipped fragment can be half an escape sequence or half a secret.
		if i := bytes.LastIndexByte(excerpt.head, '\n'); i >= 0 {
			excerpt.head = excerpt.head[:i+1]
		} else {
			excerpt.head = nil
		}
		if i := bytes.IndexByte(excerpt.tail, '\n'); i >= 0 {
			excerpt.tail = excerpt.tail[i+1:]
		} else {
			excerpt.tail = nil
		}
		return cleanTerminalBytes(excerpt.head) + "\n" +
			i18n.T("terminal_middle_omitted", "[Earlier terminal output omitted at the capture limit.]") +
			"\n" + cleanTerminalBytes(excerpt.tail)
	}
	return cleanTerminalBytes(append(excerpt.head, excerpt.tail...))
}

func (c *terminalCapture) recent(start int64, limit int) ([]byte, int64) {
	start = max(start, c.length-int64(limit))
	if max(start, int64(len(c.head))) < c.tailStart() {
		start = c.tailStart()
	}
	var out []byte
	if start < int64(len(c.head)) {
		out = bytes.Clone(c.head[start:])
	}
	return append(out, c.copyTailFrom(start)...), start
}
