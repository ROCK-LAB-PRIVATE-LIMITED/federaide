package activeskill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
)

func (l Library) Manage(name, action, newName string) error {
	path, err := l.dir(false, name)
	if err != nil {
		return err
	}
	m, err := parseManifest(path)
	if err != nil {
		return err
	}
	switch action {
	case "remove":
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		l.removeEnvironment(m.Environment)
	case "rename":
		destination, err := l.dir(false, newName)
		if err != nil {
			return err
		}
		filter, err := l.Keys.ManagedSecretFilter(l.Team)
		if err != nil {
			return err
		}
		if filter.Contains(newName) {
			return invalid()
		}
		if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
			return invalid()
		}
		if err := os.Rename(path, destination); err != nil {
			return err
		}
		m.Name = newName
		if err := writeDefinition(destination, m); err != nil {
			return errors.Join(err, os.Rename(destination, path))
		}
	default:
		return invalid()
	}
	return nil
}

func writeDefinition(path string, m Manifest) error {
	if err := saveManifest(path, m); err != nil {
		return err
	}
	schema := map[string]any{"name": m.Name, "description": m.Description, "arg_order": m.ArgOrder}
	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return err
	}
	return config.AtomicWriteFile(filepath.Join(path, "schema.json"), data, 0o600)
}

type Revision struct {
	Action, File, Source, Content, Documentation, Description, CommitMessage string
	Dependencies, ArgOrder                                                   []string
	StartLine, EndLine                                                       int
}

func (l Library) Revise(ctx context.Context, name string, rev Revision) (string, error) {
	path, err := l.dir(false, name)
	if err != nil {
		return "", err
	}
	m, err := parseManifest(path)
	if err != nil {
		return "", err
	}
	filter, err := l.Keys.ManagedSecretFilter(l.Team)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", err
	}
	defer root.Close()

	file := "manual.md"
	if rev.File != "manual" && rev.File != "documentation" && rev.File != "manual.md" {
		file = filepath.Join("logic", rev.File)
		if !filepath.IsLocal(rev.File) || rev.File == "." || filter.Contains(rev.File) {
			file = ""
		}
	}
	switch rev.Action {
	case "list":
		var files []string
		err := fs.WalkDir(root.FS(), "logic", func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, strings.TrimPrefix(path, "logic/"))
			}
			return err
		})
		return filter.Redact(strings.Join(append([]string{"manual"}, files...), "\n")), err
	case "read":
		if file == "" {
			return "", invalid()
		}
		raw, err := readLimited(root, file)
		if err != nil {
			return "", err
		}
		rows := strings.Split(strings.TrimSuffix(filter.Redact(string(raw)), "\n"), "\n")
		for i := range rows {
			rows[i] = fmt.Sprintf("%d  %s", i+1, rows[i])
		}
		return strings.Join(rows, "\n"), nil
	case "install":
		if len(rev.Dependencies) == 0 {
			return "", invalid()
		}
		next := m
		next.Dependencies = append([]string(nil), m.Dependencies...)
		for _, dep := range rev.Dependencies {
			next.Dependencies = append(next.Dependencies, filter.Redact(dep))
		}
		next.Environment, err = l.createEnvironment(ctx)
		if err != nil {
			return "", err
		}
		out, err := l.run(ctx, path, next, next.TestInput, true, filter)
		if err != nil {
			l.removeEnvironment(next.Environment)
			return out, err
		}
		if err := saveManifest(path, next); err != nil {
			l.removeEnvironment(next.Environment)
			return out, err
		}
		l.removeEnvironment(m.Environment)
		m = next
	case "edit", "replace":
		if file == "" {
			return "", invalid()
		}
		if rev.Source != "" {
			relative, err := l.workspaceSource(rev.Source, filter)
			if err != nil {
				return "", err
			}
			source, err := os.OpenRoot(l.Workspace)
			if err != nil {
				return "", err
			}
			raw, err := readLimited(source, relative)
			_ = source.Close()
			if err != nil {
				return "", err
			}
			rev.Content = string(raw)
		}
		content := filter.Redact(rev.Content)
		if rev.StartLine > 0 || rev.EndLine > 0 {
			raw, err := readLimited(root, file)
			if err != nil {
				return "", err
			}
			lines := strings.SplitAfter(string(raw), "\n")
			if rev.StartLine < 1 || rev.EndLine < rev.StartLine || rev.EndLine > len(lines) {
				return "", invalid()
			}
			if content != "" && !strings.HasSuffix(content, "\n") && rev.EndLine < len(lines) {
				content += "\n"
			}
			content = strings.Join(lines[:rev.StartLine-1], "") + content + strings.Join(lines[rev.EndLine:], "")
		}
		if file != "manual.md" && m.Passed {
			m.Passed = false
			if err := saveManifest(path, m); err != nil {
				return "", err
			}
		}
		if err := writeSkillFile(root, file, filter.Redact(content)); err != nil {
			return "", err
		}
	case "test":
		out, err := l.run(ctx, path, m, m.TestInput, false, filter)
		if m.Passed != (err == nil) {
			m.Passed = err == nil
			if saveErr := saveManifest(path, m); saveErr != nil {
				return out, saveErr
			}
		}
		return out, err
	case "commit", "documentation":
	default:
		return "", invalid()
	}
	if rev.Documentation != "" {
		if err := writeSkillFile(root, "manual.md", filter.Redact(rev.Documentation)); err != nil {
			return "", err
		}
	}
	if rev.Description != "" || rev.ArgOrder != nil {
		if rev.Description != "" {
			m.Description = filter.Redact(rev.Description)
		}
		if rev.ArgOrder != nil {
			for _, arg := range rev.ArgOrder {
				if !namePattern.MatchString(strings.TrimLeft(arg, "-")) || filter.Contains(arg) {
					return "", invalid()
				}
			}
			m.ArgOrder = rev.ArgOrder
		}
		if err := writeDefinition(path, m); err != nil {
			return "", err
		}
	}
	message := rev.CommitMessage
	if message == "" {
		message = "Update active skill"
	}
	return "", commit(ctx, path, filter, message)
}

func writeSkillFile(root *os.Root, path, value string) error {
	if len(value) > fileLimit {
		return invalid()
	}
	mode := fs.FileMode(0o600)
	if info, err := root.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return invalid()
		}
		mode |= info.Mode().Perm() & 0o100
	}
	if err := root.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Write a sibling temporary file within the same confined directory.
	temp := path + ".federaide-edit"
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, err = f.WriteString(value)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(temp, path)
}
