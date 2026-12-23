package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

func binaryTextError() error {
	return errors.New(i18n.T("read_binary_file", "binary or non-UTF-8 file (only UTF-8 text and supported media are readable)"))
}

type textStreamValidator struct {
	pending []byte
}

func (v *textStreamValidator) accept(data []byte, eof bool) error {
	if len(v.pending) != 0 {
		data = append(v.pending, data...)
		v.pending = nil
	}
	if !eof {
		end := completeUTF8Prefix(data)
		v.pending = bytes.Clone(data[end:])
		data = data[:end]
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return binaryTextError()
	}
	return nil
}

// Stream the whole text file to find its actual tail without retaining the
// middle. Long lines need a byte limit because line counts alone do not help.
func defaultTextPreview(ctx context.Context, workspace, path, display string, maxBytes, maxLines int, lowMem bool) (string, error) {
	f, err := os.OpenInRoot(workspace, path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	n := max(1, min(maxLines, config.LoadGlobalSettings().ToolOutputContextLines))
	lineBudget := min(4096, maxBytes/(2*n))
	first := make([]string, 0, n)
	last := make([]string, 0, n)
	read := bufio.NewReaderSize(f, 32*1024)
	var validator textStreamValidator
	line := make([]byte, 0, lineBudget)
	clipped := false
	total := 0
	for iteration := 0; ; iteration++ {
		if iteration%64 == 0 {
			if lowMem {
				runtime.Gosched()
			}
			if ctx != nil && ctx.Err() != nil {
				return "", ctx.Err()
			}
		}
		part, readErr := read.ReadSlice('\n')
		if readErr != nil && readErr != io.EOF && readErr != bufio.ErrBufferFull {
			return "", readErr
		}
		if err := validator.accept(part, readErr == io.EOF); err != nil {
			return "", err
		}
		if readErr == io.EOF && len(part) == 0 && len(line) == 0 && !clipped && total > 0 {
			break
		}
		part = bytes.TrimSuffix(part, []byte("\n"))
		count := min(len(part), lineBudget-len(line))
		line = append(line, part[:count]...)
		clipped = clipped || count < len(part)
		if readErr == bufio.ErrBufferFull {
			continue
		}

		total++
		text := string(line)
		if clipped {
			text = string(line[:completeUTF8Prefix(line)]) + i18n.T("read_line_clipped", " … [line shortened]")
		}
		if total <= n {
			first = append(first, text)
		} else if len(last) < n {
			last = append(last, text)
		} else {
			last[(total-n-1)%n] = text
		}
		line, clipped = line[:0], false
		if readErr == io.EOF {
			break
		}
	}

	var out strings.Builder
	fmt.Fprintln(&out, i18n.Tf("read_preview_heading", "--- %s (%d lines) ---", display, total))
	out.WriteString(FormatNumberedLines(first, 1, total))
	tailStart := total - len(last) + 1
	if omitted := tailStart - len(first) - 1; omitted > 0 {
		fmt.Fprintf(&out, "\n%s", i18n.Tf("read_preview_omitted", "… %d lines omitted. Use start_line and end_line to read a specific range.", omitted))
	}
	if len(last) > 0 {
		next := max(0, total-2*n) % n
		if next > 0 {
			ordered := append(append(make([]string, 0, len(last)), last[next:]...), last[:next]...)
			last = ordered
		}
		out.WriteString("\n" + FormatNumberedLines(last, tailStart, total))
	}
	return out.String(), nil
}
