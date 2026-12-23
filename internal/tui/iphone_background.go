package tui

import (
	"bytes"
	"io"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/x/ansi"
)

// The model publishes dimensions and the SGR fill together. Only the renderer
// touches row and painted, under Bubble Tea's renderer lock.
type primarySurface struct {
	frame   atomic.Pointer[primarySize]
	painted *primarySize
	row     int
}
type primarySize struct {
	width, height int
	fill          string
}

func (s *primarySurface) resize(width, height int, fill string) {
	if width <= 0 || height <= 0 || fill == "" {
		return
	}
	next := primarySize{width, height, fill}
	if prev := s.frame.Load(); prev == nil || *prev != next {
		s.frame.Store(&next)
	}
}

func (s *primarySurface) home() {
	s.row = 1
	s.painted = nil
}

// When the live area shrinks, the renderer erases from the final cursor
// cell through the bottom. Replace that erase with explicit colored cells:
// iSH erases to its own default, including the last cell of the footer.
func (s *primarySurface) write(out io.Writer, frame []byte) (int, error) {
	tail := s.below(frame)
	erase := ansi.EraseScreenBelow + "\r"
	strip := s.painted != nil && bytes.HasSuffix(frame, []byte(erase))
	if !strip && tail == "" {
		return out.Write(frame)
	}
	data := make([]byte, 0, len(frame)+len(tail))
	if strip {
		data = append(data, frame[:len(frame)-len(erase)]...)
		data = append(data, '\r')
	} else {
		data = append(data, frame...)
	}
	data = append(data, tail...)
	n, err := out.Write(data)
	if err != nil {
		return min(n, len(frame)), err
	}
	return len(frame), nil
}

// Bubble Tea's inline flush moves up to the first live line, emits one LF
// per row advanced (including queued scrollback), then returns to column 1.
// Alternate-screen frames end with CUP instead. Never add lines to the live
// view: doing so would push the visible history into native scrollback.
func (s *primarySurface) below(frame []byte) string {
	size := s.frame.Load()
	if size == nil || len(frame) == 0 || frame[len(frame)-1] != '\r' {
		return ""
	}
	up := 0
	if bytes.HasPrefix(frame, []byte("\x1b[")) {
		i := 2
		for i < len(frame) && frame[i] >= '0' && frame[i] <= '9' {
			up = up*10 + int(frame[i]-'0')
			i++
		}
		if i < len(frame) && frame[i] == 'A' {
			up = max(1, up)
		} else {
			up = 0
		}
	}
	prev := s.row
	s.row = min(size.height, max(1, prev-up)+bytes.Count(frame, []byte{'\n'}))
	// Existing blank rows survive ordinary repaints and growing frames.
	if size == s.painted && s.row >= prev && !bytes.HasSuffix(frame, []byte(ansi.EraseScreenBelow+"\r")) {
		return ""
	}
	s.painted = size
	if s.row == size.height {
		return ""
	}
	var out strings.Builder
	out.WriteString(size.fill)
	spaces := strings.Repeat(" ", size.width)
	for row := s.row + 1; row <= size.height; row++ {
		out.WriteString(ansi.CursorPosition(1, row))
		out.WriteString(spaces)
	}
	out.WriteString(ansi.ResetStyle)
	out.WriteString(ansi.CursorPosition(1, s.row))
	return out.String()
}
