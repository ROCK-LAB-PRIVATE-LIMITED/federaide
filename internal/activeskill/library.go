// Package activeskill stages, validates and runs reusable agent tools.
package activeskill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

const fileLimit = 8 << 20
const treeLimit = 128 << 20

var namePattern = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_-]{0,63}$")

type Library struct {
	Team, Workspace, Agent string
	Keys                   *config.Keystore
}

type Manifest struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	EntryPoint   string         `json:"entry_point"`
	ArgOrder     []string       `json:"arg_order,omitempty"`
	TestInput    map[string]any `json:"test_input"`
	Dependencies []string       `json:"dependencies,omitempty"`
	LocalDeps    []string       `json:"custom_dependency_paths,omitempty"`
	Before       []string       `json:"pre_install_commands,omitempty"`
	Environment  string         `json:"environment,omitempty"`
	Passed       bool           `json:"test_passed"`
}

func (l Library) root() string {
	return filepath.Join(l.Team, "agents", "skills", config.SafeAgentName(l.Agent))
}

func (l Library) dir(staged bool, name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", invalid()
	}
	bucket := "active_tools"
	if staged {
		bucket = "staged_tools"
	}
	return filepath.Join(l.root(), bucket, name), nil
}

func invalid() error {
	return errors.New(i18n.T("active_skill_invalid", "Invalid active skill name, path, or arguments."))
}

func readLimited(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > fileLimit {
		return nil, invalid()
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, fileLimit+1))
	if len(data) > fileLimit {
		return nil, invalid()
	}
	return data, err
}

func parseManifest(path string) (Manifest, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return Manifest{}, err
	}
	defer root.Close()
	raw, err := readLimited(root, "metadata.json")
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, err
	}
	// Accept the original FEDERaiDE package layout and schema fields.
	if raw, err := readLimited(root, "schema.json"); err == nil {
		var schema struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			ArgOrder    []string `json:"arg_order"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			return m, err
		}
		m.Name, m.Description = schema.Name, schema.Description
		if schema.ArgOrder != nil {
			m.ArgOrder = schema.ArgOrder
		}
	}
	if m.Name == "" {
		m.Name = filepath.Base(path)
	}
	if !namePattern.MatchString(m.Name) || !filepath.IsLocal(m.EntryPoint) || m.EntryPoint == "." ||
		(m.Environment != "" && (!filepath.IsLocal(m.Environment) || filepath.Base(m.Environment) != m.Environment)) {
		return m, invalid()
	}
	return m, nil
}

func saveManifest(path string, m Manifest) error {
	f, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return config.AtomicWriteFile(filepath.Join(path, "metadata.json"), f, 0o600)
}

func (l Library) List() []Manifest {
	entries, _ := os.ReadDir(filepath.Join(l.root(), "active_tools"))
	var result []Manifest
	for _, entry := range entries {
		if !entry.IsDir() || !namePattern.MatchString(entry.Name()) {
			continue
		}
		path, _ := l.dir(false, entry.Name())
		m, err := parseManifest(path)
		if err == nil && m.Name == entry.Name() && m.Passed {
			result = append(result, m)
		}
	}
	return result
}

func (l Library) describe(path string, m Manifest) string {
	root, err := os.OpenRoot(path)
	if err != nil {
		return ""
	}
	defer root.Close()
	manual, _ := readLimited(root, "manual.md")
	b, _ := json.MarshalIndent(m, "", "  ")
	return string(b) + "\n\n" + string(manual)
}

func (l Library) Describe(name string) (string, bool) {
	path, err := l.dir(false, name)
	if err != nil {
		return "", false
	}
	m, err := parseManifest(path)
	if err != nil || !m.Passed {
		return "", false
	}
	return l.describe(path, m), true
}

func (l Library) copyTree(ctx context.Context, root *os.Root, source, dest string, filter config.SecretFilter, budget *int64) error {
	if !filepath.IsLocal(source) {
		return invalid()
	}
	return fs.WalkDir(root.FS(), filepath.ToSlash(source), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.Name() == ".git" || entry.Name() == "__pycache__" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(source, filepath.FromSlash(path))
		if err != nil || filter.Contains(rel) || entry.Type()&fs.ModeSymlink != 0 {
			return invalid()
		}
		target := filepath.Join(dest, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := readLimited(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		*budget -= int64(len(data))
		if *budget < 0 {
			return invalid()
		}
		if filter.Contains(string(data)) {
			if !utf8.Valid(data) {
				return errors.New(i18n.T("active_skill_secret_binary", "A binary skill file contains a saved secret. Remove the secret before staging it."))
			}
			data = []byte(filter.Redact(string(data)))
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600|info.Mode().Perm()&0o100)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(data)
		return errors.Join(writeErr, f.Close())
	})
}

func (l Library) workspaceSource(path string, filter config.SecretFilter) (string, error) {
	if filepath.IsAbs(path) {
		relative, err := filepath.Rel(l.Workspace, path)
		if err != nil {
			return "", invalid()
		}
		path = relative
	}
	if !filepath.IsLocal(path) || filepath.Clean(path) == "." || filter.Contains(path) {
		return "", invalid()
	}
	return filepath.Clean(path), nil
}

func (l Library) Prepare(ctx context.Context, sources []string, m Manifest) (string, error) {
	target, err := l.dir(true, m.Name)
	if err != nil || len(sources) == 0 || !filepath.IsLocal(m.EntryPoint) || m.EntryPoint == "." {
		return "", invalid()
	}
	filter, err := l.Keys.ManagedSecretFilter(l.Team)
	if err != nil {
		return "", err
	}
	if filter.Contains(m.Name) || filter.Contains(m.EntryPoint) {
		return "", invalid()
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	clean, err := filter.RedactJSON(raw)
	if err != nil || json.Unmarshal(clean, &m) != nil {
		return "", invalid()
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(target), ".prepare-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	root, err := os.OpenRoot(l.Workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	remaining := int64(treeLimit)
	for _, src := range sources {
		src, err = l.workspaceSource(src, filter)
		if err != nil {
			return "", err
		}
		if err := l.copyTree(ctx, root, src, filepath.Join(tmp, "logic", filepath.Base(src)), filter, &remaining); err != nil {
			return "", err
		}
	}
	for i, src := range m.LocalDeps {
		src, err = l.workspaceSource(src, filter)
		if err != nil {
			return "", err
		}
		dest := filepath.Join(".dependencies", fmt.Sprint(i), filepath.Base(src))
		if err := l.copyTree(ctx, root, src, filepath.Join(tmp, "logic", dest), filter, &remaining); err != nil {
			return "", err
		}
		m.LocalDeps[i] = dest
	}

	previous, _ := parseManifest(target)
	if needsPython(m) {
		m.Environment, err = l.createEnvironment(ctx)
		if err != nil {
			return "", err
		}
	}
	out, runErr := l.run(ctx, tmp, m, m.TestInput, true, filter)
	m.Passed = runErr == nil
	if !m.Passed {
		l.removeEnvironment(m.Environment)
		m.Environment = ""
	}
	if err := saveManifest(tmp, m); err != nil {
		l.removeEnvironment(m.Environment)
		return out, err
	}
	if err := replaceDirectory(tmp, target); err != nil {
		l.removeEnvironment(m.Environment)
		return out, err
	}
	l.removeEnvironment(previous.Environment)
	return out, runErr
}

func replaceDirectory(from, to string) error {
	saved, err := os.MkdirTemp(filepath.Dir(to), ".replace-")
	if err != nil {
		return err
	}
	old := filepath.Join(saved, "previous")
	if err := os.Rename(to, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(saved)
		return err
	}
	if err := os.Rename(from, to); err != nil {
		if _, statErr := os.Lstat(old); statErr == nil {
			if rollbackErr := os.Rename(old, to); rollbackErr != nil {
				return errors.Join(err, rollbackErr)
			}
		}
		_ = os.Remove(saved)
		return err
	}
	return os.RemoveAll(saved)
}

func (l Library) Finalize(ctx context.Context, name, description, manual string, order []string) error {
	staged, err := l.dir(true, name)
	if err != nil {
		return err
	}
	m, err := parseManifest(staged)
	if err != nil || !m.Passed {
		return errors.New(i18n.T("active_skill_test_required", "Run a successful prepare_active_skill validation before registering this skill."))
	}
	filter, err := l.Keys.ManagedSecretFilter(l.Team)
	if err != nil {
		return err
	}
	if strings.TrimSpace(description) == "" || strings.TrimSpace(manual) == "" {
		return invalid()
	}
	m.Description = filter.Redact(description)
	if order != nil && !slices.Equal(order, m.ArgOrder) {
		for _, arg := range order {
			if !namePattern.MatchString(strings.TrimLeft(arg, "-")) || filter.Contains(arg) {
				return invalid()
			}
		}
		m.ArgOrder = order
		if _, err := l.run(ctx, staged, m, m.TestInput, false, filter); err != nil {
			return err
		}
	}
	if err := writeDefinition(staged, m); err != nil {
		return err
	}
	if err := config.AtomicWriteFile(filepath.Join(staged, "manual.md"), []byte(filter.Redact(manual)), 0o600); err != nil {
		return err
	}
	if err := commit(ctx, staged, filter, "Register active skill"); err != nil {
		return err
	}
	active, _ := l.dir(false, name)
	if err := os.MkdirAll(filepath.Dir(active), 0o700); err != nil {
		return err
	}
	previous, _ := parseManifest(active)
	if err := replaceDirectory(staged, active); err != nil {
		return err
	}
	l.removeEnvironment(previous.Environment)
	return nil
}

func (l Library) Execute(ctx context.Context, name string, args map[string]any) (string, error) {
	path, err := l.dir(false, name)
	if err != nil {
		return "", err
	}
	m, err := parseManifest(path)
	if err != nil || !m.Passed {
		return "", errors.New(i18n.T("active_skill_missing", "The requested active skill is unavailable."))
	}
	filter, err := l.Keys.ManagedSecretFilter(l.Team)
	if err != nil {
		return "", err
	}
	return l.run(ctx, path, m, args, false, filter)
}

func (l Library) createEnvironment(ctx context.Context) (string, error) {
	dir := filepath.Join(l.root(), "skill_environments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path, err := os.MkdirTemp(dir, "venv-")
	if err != nil {
		return "", err
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		python, err = exec.LookPath("python")
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		err = exec.CommandContext(ctx, python, "-m", "venv", path).Run()
	}
	if err != nil {
		_ = os.RemoveAll(path)
		return "", errors.New(i18n.T("active_skill_python", "Could not create the active skill's Python virtual environment."))
	}
	return filepath.Base(path), nil
}

func (l Library) removeEnvironment(name string) {
	if strings.HasPrefix(name, "venv-") && filepath.IsLocal(name) && filepath.Base(name) == name {
		_ = os.RemoveAll(filepath.Join(l.root(), "skill_environments", name))
	}
}
