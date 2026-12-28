package config

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/i18n"
)

const scheduledTextLimit = 64 << 10

// ScheduledTextFile reads or atomically replaces a regular text file beneath
// the selected workspace using directory-relative file APIs.
func (paths *Paths) ScheduledTextFile(relative string, content *string) (string, error) {
	if content == nil {
		return paths.scheduledFile(relative, nil, scheduledTextLimit)
	}
	return paths.scheduledFile(relative, []byte(*content), scheduledTextLimit)
}

func (paths *Paths) SaveScheduledPDF(relative string, content []byte) (string, error) {
	if !strings.EqualFold(filepath.Ext(relative), ".pdf") || !strings.HasPrefix(string(content[:min(len(content), 5)]), "%PDF-") {
		return "", errors.New(i18n.T("schedule_pdf_invalid", "The job requires a PDF output path and valid PDF data."))
	}
	return paths.scheduledFile(relative, content, 8<<20)
}

func (paths *Paths) scheduledFile(relative string, content []byte, writeLimit int) (string, error) {
	invalid := errors.New(i18n.T("schedule_file_invalid", "The job requires a valid relative path and a regular text file."))
	if !filepath.IsLocal(relative) || filepath.Clean(relative) == "." {
		return "", invalid
	}
	workspace, err := filepath.EvalSymlinks(paths.WorkspaceDir())
	if err != nil {
		return "", err
	}
	if workspace != filepath.Clean(paths.WorkspaceDir()) {
		return "", invalid
	}
	for _, private := range []string{SysDir(), paths.TeamDir()} {
		if resolved, err := filepath.EvalSymlinks(private); err == nil {
			private = resolved
		}
		if containsPath(private, workspace) || containsPath(workspace, private) {
			return "", invalid
		}
	}
	selected, err := os.Lstat(workspace)
	if err != nil || !selected.IsDir() {
		return "", invalid
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(selected, opened) {
		return "", invalid
	}
	info, err := root.Lstat(relative)
	if err == nil && !info.Mode().IsRegular() || err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", invalid
	}
	if content == nil {
		if info == nil || info.Size() > scheduledTextLimit {
			return "", invalid
		}
		file, err := root.Open(relative)
		if err != nil {
			return "", err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > scheduledTextLimit {
			return "", invalid
		}
		b, err := io.ReadAll(io.LimitReader(file, scheduledTextLimit+1))
		if err != nil || len(b) > scheduledTextLimit || !utf8.Valid(b) {
			return "", invalid
		}
		return string(b), nil
	}
	if len(content) > writeLimit {
		return "", invalid
	}
	tmp := filepath.Join(filepath.Dir(relative), ".federaide-schedule-"+rand.Text())
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer root.Remove(tmp)
	_, err = file.Write(content)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(tmp, relative)
	}
	return i18n.T("schedule_file_saved", "Saved the file in the job folder."), err
}

func containsPath(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
