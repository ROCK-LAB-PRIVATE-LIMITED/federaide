package teamgit

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

var sourceExtensions = strings.Fields(
	"asm bash c cc clj cmake cpp cs css cxx dart erl ex exs fish fs go h hpp hrl hs htm html " +
		"java js jsx kt kts lua m md mdx mm php pl proto py pyi r rb rs s scala scss sh sql " +
		"svelte swift ts tsx vue xhtml zig zon zsh")

var sourceNames = strings.Fields(
	"CMakeLists.txt Cargo.lock Cargo.toml Dockerfile Gemfile Gemfile.lock Makefile " +
		"build.gradle build.gradle.kts composer.json composer.lock deno.json deno.lock " +
		"go.mod go.sum go.work go.work.sum package.json package-lock.json pnpm-lock.yaml " +
		"pom.xml pyproject.toml requirements.txt settings.gradle settings.gradle.kts tsconfig.json uv.lock yarn.lock")

var ignoredSourceDirs = strings.Fields(
	"__pycache__ build coverage dist node_modules target vendor venv")

const workspaceIgnoreMarker = "# BEGIN FEDLITE WORKSPACE"

func ensureWorkspace(teamDir string) error {
	root, err := os.OpenRoot(teamDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if info, err := root.Lstat("workspace"); err == nil {
		if !info.IsDir() {
			return errors.New("invalid team workspace")
		}
	} else if err := root.Mkdir("workspace", 0o755); err != nil && !os.IsExist(err) {
		return err
	}

	content, err := root.ReadFile(".gitignore")
	if os.IsNotExist(err) {
		content = []byte(defaultGitignore)
	} else if err != nil {
		return err
	}
	if strings.Contains(string(content), workspaceIgnoreMarker) {
		return nil
	}
	var rules strings.Builder
	rules.Write(content)
	rules.WriteString("\n" + workspaceIgnoreMarker + "\n!/workspace/\n/workspace/**\n!/workspace/**/\n")
	for _, ext := range sourceExtensions {
		fmt.Fprintf(&rules, "!/workspace/**/*.%s\n", ext)
	}
	for _, name := range sourceNames {
		fmt.Fprintf(&rules, "!/workspace/**/%s\n", name)
	}
	rules.WriteString("/workspace/**/.*\n")
	for _, dir := range ignoredSourceDirs {
		fmt.Fprintf(&rules, "/workspace/**/%s/\n", dir)
	}
	rules.WriteString("# END FEDLITE WORKSPACE\n")
	return config.AtomicWriteFile(filepath.Join(teamDir, ".gitignore"), []byte(rules.String()), 0o644)
}

func isWorkspacePath(name string) bool {
	return name == "workspace" || strings.HasPrefix(name, "workspace/")
}

func allowedSourcePath(name string) bool {
	rel, ok := strings.CutPrefix(name, "workspace/")
	if !ok || rel == "" || strings.HasSuffix(rel, "/") {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, dir := range parts[:len(parts)-1] {
		if strings.HasPrefix(dir, ".") || slices.Contains(ignoredSourceDirs, dir) {
			return false
		}
	}
	base := parts[len(parts)-1]
	return !strings.HasPrefix(base, ".") && (slices.Contains(sourceNames, base) ||
		slices.Contains(sourceExtensions, strings.TrimPrefix(path.Ext(base), ".")))
}

func checkpointError() error {
	return errors.New(i18n.T("team_git_checkpoint_failed", "Could not create the team checkpoint."))
}

func secretCheckError() error {
	return errors.New(i18n.T("team_git_secret_check_failed", "Could not check the team repository for saved secrets."))
}

func secretFound() error {
	return errors.New(i18n.T("team_git_secret_detected", "Team Git operation stopped because a saved secret was found in the files or commit history."))
}

func checkpointGit(ctx context.Context, teamDir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"--literal-pathspecs", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false",
	}, args...)...)
	cmd.Dir = teamDir
	for _, entry := range cmd.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
			"GIT_REPLACE_REF_BASE", "GIT_NO_REPLACE_OBJECTS":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "GIT_NO_REPLACE_OBJECTS=1")
	return cmd
}

// checkpoint is shared by initial setup, manual sync and completed agent turns.
func checkpoint(teamDir string, ks *config.Keystore, db stateFlusher, author, message string) (bool, error) {
	if err := ensureWorkspace(teamDir); err != nil {
		return false, checkpointError()
	}
	if db != nil {
		_ = db.FlushWAL()
	}
	filter, err := ks.ManagedSecretFilter(teamDir)
	if err != nil {
		return false, secretCheckError()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	out, err := checkpointGit(ctx, teamDir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames").Output()
	if err != nil {
		return false, checkpointError()
	}
	root, err := os.OpenRoot(teamDir)
	if err != nil {
		return false, checkpointError()
	}
	defer root.Close()

	paths := make([]string, 0)
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if entry == "" {
			continue
		}
		if len(entry) < 4 || strings.Contains(entry[:2], "U") || entry[:2] == "AA" || entry[:2] == "DD" {
			return false, checkpointError()
		}
		name := entry[3:]
		info, err := root.Lstat(filepath.FromSlash(name))
		if err != nil && !os.IsNotExist(err) {
			return false, checkpointError()
		}
		if isWorkspacePath(name) {
			if info == nil && entry[1] == 'D' {
				paths = append(paths, name)
				continue
			}
			if !allowedSourcePath(name) || info != nil && !info.Mode().IsRegular() {
				continue
			}
		}
		if filter.Contains(name) {
			return false, secretFound()
		}
		if filter.HasSecrets() && info != nil && info.Mode().IsRegular() {
			localName := filepath.FromSlash(name)
			raw, err := root.ReadFile(localName)
			if err != nil {
				return false, secretCheckError()
			}
			clean, err := filter.RedactFile(raw, path.Ext(name) == ".json")
			if err != nil {
				return false, secretFound()
			}
			if !bytes.Equal(raw, clean) {
				mode := "100644"
				if info.Mode()&0o100 != 0 {
					mode = "100755"
				}
				if err := stageRedacted(ctx, teamDir, name, mode, clean, filter); err != nil {
					return false, err
				}
				continue
			}
		}
		paths = append(paths, name)
	}
	if len(paths) != 0 {
		cmd := checkpointGit(ctx, teamDir, "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
		cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
		if err := cmd.Run(); err != nil {
			return false, checkpointError()
		}
	}

	return commitStaged(ctx, teamDir, filter, true, true, "-c", "user.name="+author,
		"-c", "user.email=harness@local", "commit", "-m", filter.Redact(message))
}

func stageRedacted(ctx context.Context, dir, name, mode string, data []byte, filter config.SecretFilter) error {
	if filter.Contains(string(data)) {
		return secretFound()
	}
	hash := checkpointGit(ctx, dir, "hash-object", "-w", "--stdin")
	hash.Stdin = bytes.NewReader(data)
	id, err := hash.Output()
	if err != nil {
		return checkpointError()
	}
	index := checkpointGit(ctx, dir, "update-index", "-z", "--index-info")
	index.Stdin = strings.NewReader(mode + " " + strings.TrimSpace(string(id)) + "\t" + name + "\x00")
	if err := index.Run(); err != nil {
		return checkpointError()
	}
	return nil
}

// CommitStaged protects commits made from the IDE without adding other files.
func CommitStaged(ctx context.Context, dir string, ks *config.Keystore, teamRepo, amend bool, message string) error {
	commitMu.Lock()
	defer commitMu.Unlock()
	filter, err := ks.ManagedSecretFilter(dir)
	if err != nil {
		return secretCheckError()
	}
	args := []string{"commit"}
	if amend {
		args = append(args, "--amend")
	}
	_, err = commitStaged(ctx, dir, filter, teamRepo, false, append(args, "-m", filter.Redact(message))...)
	return err
}

func CommitRelay(ctx context.Context, dir string, ks *config.Keystore, message string) error {
	commitMu.Lock()
	defer commitMu.Unlock()
	filter, err := ks.ManagedSecretFilter(dir)
	if err != nil {
		return secretCheckError()
	}
	_, err = commitStaged(ctx, dir, filter, false, true, "-c", "user.name=FED-LITE-Mesh",
		"-c", "user.email=mesh@local", "commit", "-m", filter.Redact(message))
	return err
}

func commitStaged(ctx context.Context, dir string, filter config.SecretFilter, teamRepo, skipEmpty bool, args ...string) (bool, error) {
	out, err := checkpointGit(ctx, dir, "diff", "--cached", "--raw", "-z", "--no-renames", "--no-abbrev").Output()
	if err != nil {
		return false, checkpointError()
	}
	if len(out) != 0 {
		entries := strings.Split(string(out[:len(out)-1]), "\x00")
		if len(entries)%2 != 0 {
			return false, checkpointError()
		}
		for i := 0; i < len(entries); i += 2 {
			fields, name := strings.Fields(entries[i]), entries[i+1]
			if len(fields) != 5 {
				return false, checkpointError()
			}
			if filter.Contains(name) {
				return false, secretFound()
			}
			mode := fields[1]
			if mode == "000000" {
				continue
			}
			if teamRepo && isWorkspacePath(name) && (!allowedSourcePath(name) || mode != "100644" && mode != "100755") {
				return false, errors.New(i18n.T("team_git_excluded_staged_file", "The Git index contains an excluded workspace file. Unstage it before creating a team checkpoint."))
			}
			if !filter.HasSecrets() || mode == "160000" {
				continue
			}
			raw, err := checkpointGit(ctx, dir, "cat-file", "blob", fields[3]).Output()
			if err != nil {
				return false, secretCheckError()
			}
			clean, err := filter.RedactFile(raw, path.Ext(name) == ".json")
			if err != nil {
				return false, secretFound()
			}
			if !bytes.Equal(raw, clean) {
				if mode == "120000" {
					return false, secretFound()
				}
				if err := stageRedacted(ctx, dir, name, mode, clean, filter); err != nil {
					return false, err
				}
			}
		}
	}
	hasChanges := checkpointGit(ctx, dir, "diff", "--cached", "--quiet").Run()
	canAmend := slices.Contains(args, "--amend")
	if hasChanges == nil && !canAmend && skipEmpty {
		return false, nil
	}
	if output, err := checkpointGit(ctx, dir, args...).CombinedOutput(); err != nil {
		if !skipEmpty && len(output) != 0 {
			return false, errors.New(filter.Redact(strings.TrimSpace(string(output))))
		}
		return false, checkpointError()
	}
	return true, nil
}

func scanObjects(ctx context.Context, teamDir string, ids io.Reader, filter config.SecretFilter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := checkpointGit(ctx, teamDir, "cat-file", "--batch")
	cmd.Stdin = ids
	output, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return secretCheckError()
	}
	finished := false
	defer func() {
		if !finished {
			cancel()
			_ = cmd.Wait()
		}
	}()
	reader := bufio.NewReader(output)
	for {
		header, err := reader.ReadString('\n')
		if err == io.EOF && header == "" {
			break
		}
		fields := strings.Fields(header)
		if err != nil || len(fields) != 3 {
			return secretCheckError()
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			return secretCheckError()
		}
		object := &io.LimitedReader{R: reader, N: size}
		if fields[1] == "tree" {
			if err := scanTreeNames(object, len(fields[0])/2, filter); err != nil {
				return err
			}
		} else {
			found, err := filter.ContainsReader(object)
			if err != nil {
				return secretCheckError()
			}
			if found {
				return secretFound()
			}
		}
		if separator, err := reader.ReadByte(); err != nil || separator != '\n' || object.N != 0 {
			return secretCheckError()
		}
	}
	err = cmd.Wait()
	finished = true
	if err != nil {
		return secretCheckError()
	}
	return nil
}

// Tree entries contain the mode, a space, a name, a NUL and a binary ID.
func scanTreeNames(object io.Reader, idSize int, filter config.SecretFilter) error {
	reader := bufio.NewReader(object)
	for {
		entry, err := reader.ReadString(0)
		if err == io.EOF && entry == "" {
			return nil
		}
		_, name, ok := strings.Cut(entry, " ")
		if err != nil || !ok {
			return secretCheckError()
		}
		if filter.Contains(strings.TrimSuffix(name, "\x00")) {
			return secretFound()
		}
		if _, err := io.CopyN(io.Discard, reader, int64(idSize)); err != nil {
			return secretCheckError()
		}
	}
}

// Inspect the branch that would be pushed, including commits created in the IDE
// or terminal before the secret was registered.
func CheckPushHistory(ctx context.Context, teamDir, revision string, ks *config.Keystore) error {
	filter, err := ks.ManagedSecretFilter(teamDir)
	if err != nil {
		return secretCheckError()
	}
	if !filter.HasSecrets() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	out, err := checkpointGit(ctx, teamDir, "rev-list", "--objects", revision).Output()
	if err != nil {
		return secretCheckError()
	}
	var objects strings.Builder
	for line := range strings.SplitSeq(string(out), "\n") {
		if line == "" {
			continue
		}
		id, name, _ := strings.Cut(line, " ")
		if filter.Contains(name) {
			return secretFound()
		}
		objects.WriteString(id + "\n")
	}
	return scanObjects(ctx, teamDir, strings.NewReader(objects.String()), filter)
}
