package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

// Reopen the published path (including save-as) in a separate read-only job.
// A failed inspection must never invite a retry of an already applied edit.
func officeSaveResult(ctx context.Context, workspace, dst string, operations int, feedback bool) string {
	saved := "Successfully saved " + dst
	if !feedback {
		return saved
	}
	var report strings.Builder
	job := officeJob{Path: dst, PerEnd: config.LoadGlobalSettings().ToolOutputContextLines}
	if err := runOffice(ctx, workspace, job, &report); err != nil {
		return saved + "\n" + i18n.Tf("office_inspection_failed", "Saved, but inspection failed (%s). Use read before retrying edits.", err.Error())
	}
	return saved + "\n" + i18n.Tf("office_inspection", "Saved structure after %d operation(s)", operations) + "\n" + strings.TrimSuffix(report.String(), "\n")
}

// Keep only the ends while scanning. Truncating an existing preview would
// show the end of the byte budget instead of the end of the actual file.
type officeExcerpt struct {
	head, tail []string
	total      int
	clipped    bool
}

func (e *officeExcerpt) add(s string, n, budget int) {
	limit := min(2048, budget/(2*n))
	if len(s) > limit {
		// Preserve formatting at the end of long paragraphs and the last cells of wide rows.
		half := limit / 2
		s = s[:completeUTF8Prefix([]byte(s[:half]))] + " … " + strings.ToValidUTF8(s[len(s)-half:], "")
		e.clipped = true
	}
	// Keep document line breaks from consuming extra lines. Clone so a small
	// excerpt never retains the entire backing string of a wide row.
	s = strings.Clone(strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " "))
	switch {
	case len(e.head) < n:
		e.head = append(e.head, s)
	case len(e.tail) < n:
		e.tail = append(e.tail, s)
	default:
		e.tail[e.total%n] = s
	}
	e.total++
}

func (b *officeFile) finishExcerpt() {
	e := &b.excerpt
	for _, s := range e.head {
		fmt.Fprintln(&b.preview, s)
	}
	missing := e.total - len(e.head) - len(e.tail)
	if missing > 0 {
		fmt.Fprintln(&b.preview, i18n.Tf("office_omitted", "… %d lines omitted …", missing))
	}
	for i := range e.tail {
		fmt.Fprintln(&b.preview, e.tail[(missing+i)%len(e.tail)])
	}
	if missing > 0 || e.clipped {
		fmt.Fprintln(&b.preview, i18n.Tf("office_read_more", "Use read(path=%q) with start_line/end_line for paragraphs or rows and start_page/end_page for sheets or slides.", b.Path))
	}
}
