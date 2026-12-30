package activeskill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/termux"
)

func needsPython(m Manifest) bool {
	return strings.EqualFold(filepath.Ext(m.EntryPoint), ".py") || len(m.Dependencies)+len(m.LocalDeps) > 0
}

func pythonEnvironment(path string) (bin, python string) {
	if runtime.GOOS == "windows" {
		bin = filepath.Join(path, "Scripts")
		return bin, filepath.Join(bin, "python.exe")
	}
	bin = filepath.Join(path, "bin")
	return bin, filepath.Join(bin, "python")
}

type outputBuffer struct {
	bytes.Buffer
	limit int
}

func (out *outputBuffer) Write(p []byte) (int, error) {
	if n := min(len(p), out.limit-out.Len()); n > 0 {
		_, _ = out.Buffer.Write(p[:n])
	}
	return len(p), nil
}

func runCommand(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	if name == "git" {
		termux.PrepareGit(ctx, cmd)
	}
	cmd.WaitDelay = 2 * time.Second
	out := &outputBuffer{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if err != nil {
		// os/exec errors can contain the command or its arguments.
		err = errors.New(i18n.T("active_skill_process_failed", "The active skill process failed or timed out."))
	}
	return strings.TrimSpace(out.String()), err
}

func skillArgs(values map[string]any, order []string, expand func(string) string) ([]string, error) {
	var args []string
	var keys []string
	for key := range values {
		trimmed := strings.TrimLeft(key, "-")
		if !namePattern.MatchString(trimmed) {
			return nil, invalid()
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	format := func(value any) string {
		switch v := value.(type) {
		case string:
			return expand(v)
		default:
			b, _ := json.Marshal(expandValue(value, expand))
			return string(b)
		}
	}
	for _, key := range order {
		if !namePattern.MatchString(strings.TrimLeft(key, "-")) {
			return nil, invalid()
		}
		value := values[key]
		if value == nil {
			value = values[strings.TrimLeft(key, "-")]
		}
		switch v := value.(type) {
		case nil:
			continue
		case []any:
			for _, item := range v {
				args = append(args, format(item))
			}
		default:
			args = append(args, format(v))
		}
	}
	for _, key := range keys {
		clean := strings.TrimLeft(key, "-")
		if slices.Contains(order, key) || slices.Contains(order, clean) || slices.Contains(order, "--"+clean) {
			continue
		}
		flag := "--" + clean
		switch v := values[key].(type) {
		case nil:
		case bool:
			if v {
				args = append(args, flag)
			}
		case []any:
			simple := true
			for _, item := range v {
				switch item.(type) {
				case string, float64, json.Number:
				default:
					simple = false
				}
			}
			args = append(args, flag)
			if simple {
				for _, item := range v {
					args = append(args, format(item))
				}
			} else {
				args = append(args, format(v))
			}
		default:
			args = append(args, flag, format(v))
		}
	}
	return args, nil
}

func expandValue(value any, expand func(string) string) any {
	switch v := value.(type) {
	case string:
		return expand(v)
	case []any:
		dst := make([]any, len(v))
		for i, item := range v {
			dst[i] = expandValue(item, expand)
		}
		return dst
	case map[string]any:
		dst := make(map[string]any, len(v))
		for key, item := range v {
			dst[key] = expandValue(item, expand)
		}
		return dst
	default:
		return value
	}
}

func cleanEnvironment() []string {
	var clean []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		key = strings.ToUpper(key)
		if !strings.HasSuffix(key, "_API_KEY") && !strings.HasSuffix(key, "_API_TOKEN") && !strings.HasPrefix(key, "GIT_") && !strings.HasPrefix(key, "FEDLITE_SECRET_") && key != "VIRTUAL_ENV" {
			clean = append(clean, item)
		}
	}
	return clean
}

func (l Library) run(ctx context.Context, path string, m Manifest, input map[string]any, install bool, filter config.SecretFilter, pin ...scheduledApproval) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	scratch, err := os.MkdirTemp("", "fedlite-active-skill-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	scratch, err = filepath.EvalSymlinks(scratch)
	if err != nil {
		return "", err
	}

	root, err := os.OpenRoot(filepath.Join(path, "logic"))
	if err != nil {
		return "", err
	}
	defer root.Close()
	remaining := int64(treeLimit)
	if err := l.copyTree(ctx, root, ".", scratch, filter, &remaining); err != nil {
		return "", err
	}
	if len(pin) != 0 {
		fingerprint, err := scheduledFingerprint(ctx, scratch, m)
		if err != nil || fingerprint != pin[0].fingerprint {
			return "", invalid()
		}
		// Inspect the same snapshot that will execute for secret references.
		snapshot, err := os.OpenRoot(scratch)
		if err != nil {
			return "", err
		}
		defer snapshot.Close()
		root = snapshot
	}

	// Resolve explicit environment references from this package. Keep the source
	// tree, metadata, Git objects and command logs free of expanded credentials.
	secretEnv := make(map[string]bool)
	addReferences := func(text string) {
		for _, entry := range filter.Environment(text) {
			secretEnv[entry] = true
		}
	}
	for _, cmd := range m.Before {
		addReferences(cmd)
	}
	if err := fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			data, err := readLimited(root, path)
			if err != nil {
				return err
			}
			addReferences(string(data))
		}
		return ctx.Err()
	}); err != nil {
		return "", err
	}
	env := cleanEnvironment()
	if len(pin) != 0 {
		env = []string{"HOME=" + scratch, "USERPROFILE=" + scratch, "FEDLITE_WORKSPACE=" + l.Workspace}
		for _, name := range []string{"PATH", "SystemRoot", "WINDIR", "COMSPEC", "PATHEXT", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "PREFIX", "LD_LIBRARY_PATH"} {
			if value, ok := os.LookupEnv(name); ok {
				env = append(env, name+"="+value)
			}
		}
	}
	for entry := range secretEnv {
		env = append(env, entry)
	}
	var python string
	if needsPython(m) {
		venv := filepath.Join(path, "venv")
		if m.Environment != "" {
			venv = filepath.Join(l.root(), "skill_environments", m.Environment)
		}
		bin, interpreter := pythonEnvironment(venv)
		python = interpreter
		prefix := "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")
		env = append(env, prefix, "VIRTUAL_ENV="+venv, "PYTHONDONTWRITEBYTECODE=1")
	}

	var output []string
	launch := func(name string, args ...string) error {
		if len(pin) != 0 && !pin[0].authorized() {
			return invalid()
		}
		raw, err := runCommand(ctx, scratch, env, name, args...)
		if raw != "" {
			output = append(output, filter.Redact(raw))
		}
		return err
	}
	report := func(err error) (string, error) { return strings.Join(output, "\n"), err }

	for _, command := range m.Before {
		// Shell build commands use explicit environment references. Inserting a
		// keyring value into shell source would give the value syntactic meaning.
		shell, flag := "sh", "-c"
		if runtime.GOOS == "windows" {
			shell, flag = "cmd.exe", "/C"
		}
		if err := launch(shell, flag, command); err != nil {
			return report(err)
		}
	}
	if install && len(m.Dependencies)+len(m.LocalDeps) > 0 {
		pip := []string{"-m", "pip", "install", "--no-cache-dir", "--disable-pip-version-check", "--"}
		for _, dep := range m.Dependencies {
			pip = append(pip, filter.Expand(dep))
		}
		for _, dep := range m.LocalDeps {
			if !filepath.IsLocal(dep) {
				return report(invalid())
			}
			pip = append(pip, filepath.Join(scratch, dep))
		}
		if err := launch(python, pip...); err != nil {
			return report(err)
		}
	}

	entry := filepath.Join(scratch, m.EntryPoint)
	// Build commands may create the entry point. It still has to be a regular
	// file inside the scratch tree, without a symlink jump.
	resolved, err := filepath.EvalSymlinks(entry)
	if err != nil || resolved != entry {
		return report(invalid())
	}
	args, err := skillArgs(input, m.ArgOrder, filter.Expand)
	if err != nil {
		return report(err)
	}
	switch strings.ToLower(filepath.Ext(entry)) {
	case ".py":
		return report(launch(python, append([]string{entry}, args...)...))
	case ".sh":
		return report(launch("sh", append([]string{entry}, args...)...))
	case ".cmd", ".bat":
		if runtime.GOOS != "windows" {
			return report(invalid())
		}
		for _, arg := range args {
			if strings.ContainsAny(arg, "\r\n\"%&|^<>!") {
				return report(invalid())
			}
		}
		return report(launch("cmd.exe", append([]string{"/D", "/C", entry}, args...)...))
	default:
		return report(launch(entry, args...))
	}
}

func commit(ctx context.Context, dir string, filter config.SecretFilter, message string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	paths := []string{"metadata.json"}
	for _, optional := range []string{"schema.json", "manual.md", "logic"} {
		if _, err := root.Stat(optional); err == nil {
			paths = append(paths, optional)
		}
	}
	type checkedFile struct {
		name, mode string
		content    []byte
	}
	var checked []checkedFile
	hasRedactions := false
	for _, name := range paths {
		if err := fs.WalkDir(root.FS(), name, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if filter.Contains(path) {
				return invalid()
			}
			if d.IsDir() {
				return nil
			}
			data, err := readLimited(root, path)
			if err != nil {
				return err
			}
			clean, err := filter.RedactFile(data, filepath.Ext(path) == ".json")
			if err != nil || filter.Contains(string(clean)) {
				return errors.New(i18n.T("active_skill_secret_commit", "A skill file contains a saved secret. Remove the secret before committing the skill."))
			}
			hasRedactions = hasRedactions || !bytes.Equal(data, clean)
			info, err := d.Info()
			if err != nil {
				return err
			}
			mode := "100644"
			if info.Mode()&0o100 != 0 {
				mode = "100755"
			}
			checked = append(checked, checkedFile{path, mode, clean})
			return ctx.Err()
		}); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	configArgs := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "user.name=FEDERaiDE", "-c", "user.email=skills@federaide.invalid"}
	git := func(args ...string) (string, error) {
		return runCommand(ctx, dir, cleanEnvironment(), "git", append(slices.Clone(configArgs), args...)...)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); errors.Is(err, os.ErrNotExist) {
		if _, err := git("init", "--quiet"); err != nil {
			return err
		}
	}
	if hasRedactions {
		// Build a private index from HEAD so the sanitized skill can be
		// committed without touching its live files or other staged work.
		scratch, err := os.MkdirTemp("", "fedlite-skill-index-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(scratch)
		env := append(cleanEnvironment(), "GIT_INDEX_FILE="+filepath.Join(scratch, "index"))
		indexGit := func(input []byte, args ...string) (string, error) {
			cmd := exec.CommandContext(ctx, "git", append(slices.Clone(configArgs), args...)...)
			cmd.Dir, cmd.Env = dir, env
			termux.PrepareGit(ctx, cmd)
			cmd.Stdin = bytes.NewReader(input)
			out, err := cmd.Output()
			return strings.TrimSpace(string(out)), err
		}
		if _, err := git("rev-parse", "--verify", "HEAD"); err == nil {
			if _, err := indexGit(nil, "read-tree", "HEAD"); err != nil {
				return err
			}
		}
		var index bytes.Buffer
		for _, file := range checked {
			id, err := indexGit(file.content, "hash-object", "-w", "--stdin")
			if err != nil {
				return err
			}
			fmt.Fprintf(&index, "%s %s\t%s\x00", file.mode, id, file.name)
		}
		if _, err := indexGit(index.Bytes(), "update-index", "-z", "--index-info"); err != nil {
			return err
		}
		pending, err := indexGit(nil, "diff", "--cached", "--name-only")
		if err != nil || pending == "" {
			return err
		}
		if _, err := indexGit(nil, "commit", "--quiet", "-m", filter.Redact(message)); err != nil {
			return err
		}
		_, err = git(append([]string{"reset", "--quiet", "HEAD", "--"}, paths...)...)
		return err
	}
	if _, err := git(append([]string{"add", "--"}, paths...)...); err != nil {
		return err
	}
	// Commit only the audited package paths, never unrelated staged changes
	// in a package imported from the original harness.
	pending, err := git(append([]string{"status", "--porcelain", "--"}, paths...)...)
	if err != nil {
		return err
	}
	if pending == "" {
		return nil
	}
	if _, err := git(append([]string{"commit", "--quiet", "-m", filter.Redact(message), "--"}, paths...)...); err != nil {
		return err
	}
	return nil
}
