package tools

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

func ReadPath(ctx context.Context, workspaceDir, targetPath string, startLine, endLine, startPage, endPage int, logFn func(string)) string {
	rawPath := strings.TrimSpace(targetPath)
	if rawPath == "" {
		rawPath = "."
	}

	safePath, dispPath, err := GetSafePath(workspaceDir, rawPath)
	if err != nil {
		return fmt.Sprintf("Error reading '%s': %v", rawPath, err)
	}
	info, err := os.Stat(safePath)
	if err != nil {
		return fmt.Sprintf("Error reading '%s': %v", rawPath, err)
	}

	lowMem := lowMemoryPDF.Load()
	slashDisp := filepath.ToSlash(dispPath)

	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return fmt.Sprintf("Error reading '%s': expected a regular file.", slashDisp)
		}
		ext := strings.ToLower(filepath.Ext(safePath))
		if videoEnabled() && isTimedMedia(safePath) {
			if resolved, ok := workspaceMediaPath(workspaceDir, safePath); ok {
				content, _ := renderTimedInput(ctx, resolved, slashDisp, logFn)
				return content
			}
			return fmt.Sprintf("Error reading '%s': media path escapes the workspace.", slashDisp)
		}
		if startPage == 0 && endPage == 0 && videoEnabled() && ext == ".gif" {
			if resolved, ok := workspaceMediaPath(workspaceDir, safePath); ok {
				if content, sampled := spacedGIFAttachment(ctx, resolved); sampled {
					return content
				}
			}
		}
		if ampersandImageExts[ext] {
			if logFn != nil {
				logFn("Converting image '" + slashDisp + "' to PNG...")
			}
			request := pdfPageRange{first: startPage, last: endPage, defaultCount: 20}
			if lowMem {
				request.defaultCount, request.maxCount = 6, 6
			}
			result, err := renderImageToPNGs(ctx, safePath, request)
			if err != nil {
				return fmt.Sprintf("Error reading image '%s': %v", slashDisp, err)
			}
			if result.total == 1 {
				return fmt.Sprintf("Image '%s' (converted to PNG):\n[Attached Image: %s]", slashDisp, result.paths[0])
			}
			var sb strings.Builder
			last := result.first + len(result.paths) - 1
			fmt.Fprintf(&sb, "GIF '%s' (frames %d-%d of %d rendered as PNG):", slashDisp, result.first, last, result.total)
			for _, frame := range result.paths {
				fmt.Fprintf(&sb, "\n[Attached Image: %s]", frame)
			}
			if last < result.total {
				fmt.Fprintf(&sb, "\n(Call read(path=%q, start_page=%d) for more frames.)", slashDisp, last+1)
			}
			return sb.String()
		}

		if ext == ".pdf" {
			if logFn != nil {
				logFn("Reading PDF '" + slashDisp + "'...")
			}
			maxPerCall, limit := 20, 0
			if lowMem {
				maxPerCall, limit = 6, 10
			}
			request := pdfPageRange{first: startPage, last: endPage, defaultCount: maxPerCall, maxCount: limit}
			result, pErr := renderPDFToPNGs(ctx, safePath, 0, request, func(page, total int) {
				if logFn != nil && total > 1 && (page == max(1, startPage) || page%5 == 0 || page == total) {
					logFn(fmt.Sprintf("Rendering PDF '%s': page %d/%d...", slashDisp, page, total))
				}
			})
			if pErr != nil {
				return fmt.Sprintf("Error reading PDF '%s': %v", slashDisp, pErr)
			}
			sPage, totalPages := result.first, result.total
			ePage := sPage + len(result.paths) - 1

			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("PDF '%s' (pages %d-%d of %d rendered as PNG):\n", slashDisp, sPage, ePage, totalPages))
			for _, page := range result.paths {
				sb.WriteString(fmt.Sprintf("[Attached Image: %s]\n", page))
			}
			if ePage < totalPages {
				sb.WriteString(fmt.Sprintf("\n(Showing pages %d-%d of %d. Call read(path=%q, start_page=%d, end_page=%d) for more pages.)",
					sPage, ePage, totalPages, slashDisp, ePage+1, ePage+min(totalPages-ePage, maxPerCall)))
			}
			return strings.TrimRight(sb.String(), "\n")
		}

		maxBytes, maxLines := 2*1024*1024, 3000
		if lowMem {
			maxBytes, maxLines = 512*1024, 1500
		}
		first := max(1, startLine)
		last := endLine
		if last <= 0 || (lowMem && last-first >= maxLines) {
			last = first + min(maxLines-1, math.MaxInt-first)
		}
		if startLine <= 0 && endLine <= 0 && info.Size() > int64(maxBytes) {
			data, clipped, err := readTextPrefix(safePath, maxBytes)
			if err != nil {
				return fmt.Sprintf("Error reading '%s': %v", slashDisp, err)
			}
			lines, extraLines := textLines(data, maxLines)
			clipped = clipped || extraLines
			if clipped {
				if logFn != nil {
					logFn(fmt.Sprintf("Read '%s' (first %d lines, truncated from %.1f KB)", slashDisp, len(lines), float64(info.Size())/1024.0))
				}
				return fmt.Sprintf("--- %s (first %d lines; file is %.1f KB, truncated) ---\n%s",
					slashDisp, len(lines), float64(info.Size())/1024.0, FormatNumberedLines(lines, 1, len(lines)))
			}
		}

		last = max(first, last)
		data, selectedLast, total, lineClipped, err := readTextRange(ctx, safePath, first, last, maxBytes, lowMem)
		if err != nil {
			return fmt.Sprintf("Error reading '%s': %v", slashDisp, err)
		}
		if first > total {
			return fmt.Sprintf("Error reading '%s': start_line %d exceeds total lines (%d).", slashDisp, first, total)
		}
		lines, _ := textLines(data, selectedLast-first+1)
		if logFn != nil {
			logFn(fmt.Sprintf("Read '%s' (lines %d-%d of %d)", slashDisp, first, selectedLast, total))
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "--- %s (lines %d-%d of %d) ---\n%s", slashDisp, first, selectedLast, total, FormatNumberedLines(lines, first, total))
		if lineClipped {
			sb.WriteString("\n\n... (Last displayed line truncated due to size cap.)")
		}
		if selectedLast < total {
			nextEnd := selectedLast + min(total-selectedLast, maxLines)
			fmt.Fprintf(&sb, "\n\n... (%d more lines — call read(path=%q, start_line=%d, end_line=%d) to continue)",
				total-selectedLast, slashDisp, selectedLast+1, nextEnd)
		}
		return sb.String()
	}

	folder, err := readTextFolder(ctx, safePath, true, lowMem, textFolderBudget(lowMem))
	if err != nil {
		return fmt.Sprintf("Error reading '%s': %v", slashDisp, err)
	}
	if logFn != nil {
		logFn(fmt.Sprintf("Read directory '%s' (%d text file(s), %d media file(s))", slashDisp, len(folder.names), len(folder.media)))
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Directory '%s':\n", slashDisp)
	if len(folder.media) > 0 {
		fmt.Fprintf(&out, "Media/PDF files (call read on individual paths to inspect): %s\n\n", strings.Join(folder.media, ", "))
	}
	if len(folder.names) > 0 {
		out.WriteString(folder.text)
	} else if len(folder.media) == 0 && folder.skipped == 0 && !folder.incomplete {
		out.WriteString("(No readable UTF-8 text, image, or PDF files found.)")
	}
	out.WriteString(folder.omissionNote())
	return strings.TrimSpace(out.String())
}

func textLines(data []byte, limit int) ([]string, bool) {
	lines := strings.SplitN(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n", limit+1)
	return lines[:min(len(lines), limit)], len(lines) > limit
}

func validateText(data []byte, clipped bool) ([]byte, error) {
	if clipped {
		for i := len(data) - 1; i >= max(0, len(data)-utf8.UTFMax+1); i-- {
			if utf8.RuneStart(data[i]) {
				if !utf8.FullRune(data[i:]) {
					data = data[:i]
				}
				break
			}
		}
	}
	if bytes.IndexByte(data, 0) != -1 || !utf8.Valid(data) {
		return nil, fmt.Errorf("binary or non-UTF8 file (only UTF-8 text, images, and PDFs are supported)")
	}
	return data, nil
}

func readTextPrefix(path string, limit int) (data []byte, clipped bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	clipped = len(data) > limit
	data, err = validateText(data[:min(len(data), limit)], clipped)
	return data, clipped, err
}

// readTextRange counts lines with a fixed-size buffer, retaining only the
// requested range up to limit bytes. ReadSlice also handles very long lines.
func readTextRange(ctx context.Context, path string, first, last, limit int, lowMem bool) (data []byte, selectedLast, total int, clipped bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0, false, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 32*1024)
	line := 1
	for iteration := 0; ; iteration++ {
		if iteration%64 == 0 {
			if lowMem {
				runtime.Gosched()
			}
			if ctx != nil && ctx.Err() != nil {
				return nil, 0, 0, false, ctx.Err()
			}
		}
		part, readErr := r.ReadSlice('\n')
		if readErr != nil && readErr != io.EOF && readErr != bufio.ErrBufferFull {
			return nil, 0, 0, false, readErr
		}
		if line >= first && line <= last {
			remaining := limit - len(data)
			if remaining > 0 {
				selectedLast = line
				data = append(data, part[:min(remaining, len(part))]...)
			}
			if line == selectedLast {
				contentBytes := len(part)
				if readErr == nil {
					contentBytes-- // The newline is only needed between displayed lines.
				}
				clipped = clipped || contentBytes > remaining
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr == nil {
			line++
		}
	}
	data, err = validateText(data, clipped)
	return data, selectedLast, line, clipped, err
}

func textFolderBudget(lowMem bool) int {
	if lowMem {
		return 120 * 1024
	}
	return 300 * 1024
}

type textFolder struct {
	text       string
	names      []string
	media      []string
	skipped    int
	incomplete bool
}

func (f textFolder) omissionNote() string {
	if f.incomplete {
		return "\n\n(Directory scan stopped at the processing limit. Read individual paths to inspect more.)"
	}
	if f.skipped > 0 {
		return fmt.Sprintf("\n\n(Skipped %d additional/large file(s) due to size cap. Read individual paths to inspect.)", f.skipped)
	}
	return ""
}

func readTextFolder(ctx context.Context, dir string, listMedia, lowMem bool, budget int) (textFolder, error) {
	var folder textFolder
	var out strings.Builder
	seen := map[string]bool{}
	visited := 0
	// Limit work on iSH even if a directory is mostly empty or binary files.
	inspectBudget := 4 * budget
	walk := filepath.WalkDir
	if lowMem {
		walk = walkTextFolderInBatches
	}
	err := walk(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if lowMem && visited%64 == 0 {
			runtime.Gosched()
		}
		visited++
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if lowMem && (visited > 4096 || inspectBudget <= 0) {
			folder.incomplete = true
			return filepath.SkipAll
		}
		if walkErr != nil {
			if path == dir {
				return walkErr
			}
			return nil
		}
		if entry.IsDir() {
			if path != dir && ampersandIgnoreDirs[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		ext := strings.ToLower(filepath.Ext(path))
		if listMedia && (ampersandImageExts[ext] || ext == ".pdf") {
			if budget < len(name)+2 {
				folder.skipped++
			} else {
				budget -= len(name) + 2
				folder.media = append(folder.media, name)
			}
			return nil
		}
		header := "--- " + name + " ---\n"
		remaining := budget - len(header) - 2
		if remaining < 0 {
			folder.skipped++
			return nil
		}
		// Stat follows symlinks, so size and type describe what Open reads.
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > int64(remaining) {
			folder.skipped++
			return nil
		}
		realPath, err := filepath.EvalSymlinks(path)
		if err == nil && seen[realPath] {
			return nil
		}
		if lowMem {
			readLimit := max(1, int(info.Size()))
			if readLimit > inspectBudget {
				folder.incomplete = true
				return filepath.SkipAll
			}
			inspectBudget -= readLimit
			remaining = min(remaining, readLimit)
		}
		data, clipped, err := readTextPrefix(path, remaining)
		if clipped {
			folder.skipped++
			return nil
		}
		if err != nil {
			return nil
		}
		if realPath != "" {
			seen[realPath] = true
		}
		budget -= len(header) + len(data) + 2
		if len(folder.names) > 0 {
			out.WriteString("\n\n")
		}
		folder.names = append(folder.names, name)
		out.WriteString(header)
		out.Write(data)
		return nil
	})
	if err == nil && ctx != nil {
		err = ctx.Err()
	}
	folder.text = out.String()
	return folder, err
}

// walkTextFolderInBatches keeps even very wide directories within the iSH
// memory budget. Desktop walks retain filepath.WalkDir's lexical order.
func walkTextFolderInBatches(root string, visit fs.WalkDirFunc) error {
	info, err := os.Lstat(root)
	if err != nil {
		return visit(root, nil, err)
	}
	var walk func(string, fs.DirEntry) error
	walk = func(path string, entry fs.DirEntry) error {
		err := visit(path, entry, nil)
		if err == filepath.SkipDir && entry.IsDir() {
			return nil
		}
		if err != nil || !entry.IsDir() {
			return err
		}
		dir, err := os.Open(path)
		if err != nil {
			return visit(path, entry, err)
		}
		defer dir.Close()
		for {
			children, err := dir.ReadDir(64)
			for _, child := range children {
				if err := walk(filepath.Join(path, child.Name()), child); err != nil {
					return err
				}
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return visit(path, entry, err)
			}
		}
	}
	if err := walk(root, fs.FileInfoToDirEntry(info)); err != filepath.SkipAll {
		return err
	}
	return nil
}
