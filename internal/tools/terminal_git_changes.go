package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type terminalGitFile struct {
	status string
	size   int64
	mod    time.Time
	mode   fs.FileMode
	exists bool
}

type terminalGitState struct {
	root  string
	files map[string]terminalGitFile
}

// Keep even an accidental large Git response out of the iSH process heap.
type terminalGitOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (b *terminalGitOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buffer.Len() {
		return 0, errors.New("Git output exceeded preview limit")
	}
	return b.buffer.Write(p)
}

func readTerminalGit(ctx context.Context, dir string, args ...string) (string, error) {
	limit := 256 << 10
	if lowMemoryPDF.Load() {
		limit = 32 << 10
	}
	out := terminalGitOutput{limit: limit}
	err := runTerminalGit(ctx, dir, &out, args...)
	return out.buffer.String(), err
}

func runTerminalGit(ctx context.Context, dir string, stdout io.Writer, args ...string) error {
	options := []string{"--no-pager", "--literal-pathspecs", "-c", "core.fsmonitor=false"}
	if lowMemoryPDF.Load() {
		options = append(options, "-c", "core.preloadIndex=false", "-c", "core.bigFileThreshold=1m")
	}
	gitArgs := append(options, args...)
	env := append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	run := func(executable string, args, env []string) error {
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir, cmd.Env, cmd.Stdout = dir, env, stdout
		return cmd.Run()
	}
	err := run("git", gitArgs, env)
	if runtime.GOOS == "android" {
		if linker, path := termuxExecLauncher(err); linker != "" {
			err = run(linker, append([]string{path}, gitArgs...), append(env, "TERMUX_EXEC__PROC_SELF_EXE="+path))
		}
	}
	return err
}

func terminalGitBefore(ctx context.Context, dir string) *terminalGitState {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	top, err := readTerminalGit(ctx, dir, "rev-parse", "--show-toplevel")
	top = strings.TrimSuffix(strings.TrimSuffix(top, "\n"), "\r")
	if err != nil || top == "" {
		return nil
	}
	files := terminalGitStatus(ctx, top)
	if files == nil {
		return nil
	}
	return &terminalGitState{root: top, files: files}
}

func terminalGitStatus(ctx context.Context, top string) map[string]terminalGitFile {
	raw, err := readTerminalGit(ctx, top, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil
	}
	defer root.Close()
	files := make(map[string]terminalGitFile)
	for row := range strings.SplitSeq(raw, "\x00") {
		if ctx.Err() != nil {
			return nil
		}
		if lowMemoryPDF.Load() {
			runtime.Gosched()
		}
		if len(row) < 4 {
			continue
		}
		path := row[3:]
		entry := terminalGitFile{status: row[:2]}
		if info, err := root.Lstat(path); err == nil {
			entry.size, entry.mod, entry.mode, entry.exists = info.Size(), info.ModTime(), info.Mode(), true
		}
		files[path] = entry
	}
	return files
}

func (before *terminalGitState) changes(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	after := terminalGitStatus(ctx, before.root)
	if after == nil {
		return ""
	}
	var paths []string
	for path, current := range after {
		if previous, ok := before.files[path]; !ok || previous != current {
			paths = append(paths, path)
		}
	}
	for path := range before.files {
		if _, ok := after[path]; !ok {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	count := len(paths)
	if count == 0 {
		return ""
	}
	const maxRows = 16
	paths = paths[:min(count, maxRows)]

	// Git can provide exact counts for files that started clean. Leave large
	// blobs and previously dirty files at the cheaper, per-file notification.
	const sizeLimit = 1 << 20
	var candidates []string
	for _, path := range paths {
		_, wasDirty := before.files[path]
		current := after[path]
		if !wasDirty && current.status != "??" &&
			(!current.exists || current.mode.IsRegular() && current.size <= sizeLimit) {
			candidates = append(candidates, path)
		}
	}
	root, _ := os.OpenRoot(before.root)
	if root != nil {
		defer root.Close()
	}
	stats := terminalGitLineCounts(ctx, before.root, root, candidates, after, sizeLimit)
	var lines []string
	for _, path := range paths {
		previous, wasDirty := before.files[path]
		current, isDirty := after[path]
		action := "Modified"
		switch {
		case isDirty && !current.exists:
			action = "Deleted"
		case !wasDirty && isDirty && (current.status == "??" || strings.HasPrefix(current.status, "A")):
			action = "Added"
		case !isDirty && (previous.status == "??" || strings.HasPrefix(previous.status, "A")):
			action = "Removed or ignored"
		}
		line := fmt.Sprintf("%s %s", action, strconv.QuoteToGraphic(path))
		if counts, ok := stats[path]; ok {
			line += " " + counts
		} else if action == "Added" && current.mode.IsRegular() && root != nil && ctx.Err() == nil {
			if added, ok := terminalGitFileLines(ctx, root, path, current, 0); ok {
				line += fmt.Sprintf(" (+%d / −0)", added)
			}
		}
		lines = append(lines, line)
	}
	if count > len(paths) {
		lines = append(lines, fmt.Sprintf("… and %d more changed files", count-len(paths)))
	}
	return strings.Join(lines, "\n")
}

type terminalGitLineCounter struct {
	lines, size int64
	maxLines    int64
	last        byte
}

func (c *terminalGitLineCounter) Write(chunk []byte) (int, error) {
	if len(chunk) == 0 {
		return 0, nil
	}
	c.size += int64(len(chunk))
	c.lines += int64(bytes.Count(chunk, []byte{'\n'}))
	c.last = chunk[len(chunk)-1]
	if bytes.IndexByte(chunk, 0) >= 0 || c.maxLines > 0 && c.count() > c.maxLines {
		return 0, errors.New("file is binary or exceeds the diff line budget")
	}
	return len(chunk), nil
}

func (c *terminalGitLineCounter) count() int64 {
	if c.size > 0 && c.last != '\n' {
		return c.lines + 1
	}
	return c.lines
}

// Count the worktree file in bounded memory, without keeping its contents.
func terminalGitFileLines(ctx context.Context, root *os.Root, path string, current terminalGitFile, maxLines int64) (int64, bool) {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	file, err := root.Open(path)
	if err != nil {
		return 0, false
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != current.size || !info.ModTime().Equal(current.mod) {
		return 0, false
	}

	var buffer [32 << 10]byte
	counter := terminalGitLineCounter{maxLines: maxLines}
	for ctx.Err() == nil {
		n, err := file.Read(buffer[:])
		if _, countErr := counter.Write(buffer[:n]); countErr != nil || counter.size > current.size {
			return 0, false
		}
		if err == io.EOF {
			info, err := file.Stat()
			if err != nil || counter.size != current.size || info.Size() != counter.size || !info.ModTime().Equal(current.mod) || ctx.Err() != nil {
				return 0, false
			}
			return counter.count(), true
		}
		if err != nil {
			return 0, false
		}
		if lowMemoryPDF.Load() {
			runtime.Gosched()
		}
	}
	return 0, false
}

func terminalGitLineCounts(ctx context.Context, top string, root *os.Root, paths []string, after map[string]terminalGitFile, sizeLimit int64) map[string]string {
	if len(paths) == 0 {
		return nil
	}
	// Check both sides before invoking Git's diff algorithm.
	tree, err := readTerminalGit(ctx, top, append([]string{"ls-tree", "-l", "-z", "HEAD", "--"}, paths...)...)
	if err != nil {
		return nil
	}
	allowed := make(map[string]bool)
	for row := range strings.SplitSeq(tree, "\x00") {
		header, path, ok := strings.Cut(row, "\t")
		fields := strings.Fields(header)
		if !ok || len(fields) != 4 || fields[1] != "blob" {
			continue
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || size > sizeLimit {
			continue
		}
		if lowMemoryPDF.Load() {
			// Git's diff allocates by number of lines. Preflight larger sides
			// on iSH so dense text cannot exhaust memory in the Git process.
			const maxLines = 16 << 10
			current := after[path]
			if current.exists && current.size > maxLines {
				if root == nil {
					continue
				}
				if _, ok := terminalGitFileLines(ctx, root, path, current, maxLines); !ok {
					continue
				}
			}
			if size > maxLines {
				counter := terminalGitLineCounter{maxLines: maxLines}
				if err := runTerminalGit(ctx, top, &counter, "cat-file", "blob", fields[2]); err != nil {
					continue
				}
			}
		}
		allowed[path] = true
	}
	args := []string{"diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "HEAD", "--"}
	for _, path := range paths {
		if allowed[path] {
			args = append(args, path)
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	raw, err := readTerminalGit(ctx, top, args...)
	if err != nil {
		return nil
	}
	counts := make(map[string]string)
	for row := range strings.SplitSeq(raw, "\x00") {
		fields := strings.SplitN(row, "\t", 3)
		if len(fields) == 3 && fields[0] != "-" && fields[1] != "-" {
			counts[fields[2]] = fmt.Sprintf("(+%s / −%s)", fields[0], fields[1])
		}
	}
	return counts
}

func (s *terminalSession) reportGitChanges(ctx context.Context, report []func(string)) {
	if len(report) == 0 || report[0] == nil || s.gitBefore == nil || ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	exited := s.exited
	s.mu.Unlock()
	if exited {
		s.gitReportOnce.Do(func() {
			if changes := s.gitBefore.changes(ctx); changes != "" {
				report[0](changes)
			}
		})
	}
}
