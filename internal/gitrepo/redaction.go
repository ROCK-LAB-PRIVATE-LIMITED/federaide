package gitrepo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/termux"
)

func guardedGit(ctx context.Context, dir string, input []byte, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir, cmd.Stdin = dir, bytes.NewReader(input)
	environment := cmd.Environ()
	cmd.Env = make([]string, 0, len(environment))
	for _, env := range environment {
		if !strings.HasPrefix(strings.ToUpper(env), "GIT_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_NO_REPLACE_OBJECTS=1")
	termux.PrepareGit(ctx, cmd)
	return cmd
}

func protectedGitError() error {
	return errors.New(i18n.T("workspace_git_secret", "Git stopped because a saved secret could not be removed safely."))
}

func (r Repository) WithWorkspaceRules(paths *config.Paths) Repository {
	dir, err := filepath.EvalSymlinks(config.WorkspaceForTeam(paths.TeamDir()))
	if err == nil && dir == r.Root {
		r.workspaceRules = WorkspaceAllowlist(paths.LoadTeamSettings())
	}
	return r
}

func (r Repository) Commit(ctx context.Context, keys *config.Keystore, message string, amend bool) error {
	secrets, err := keys.ManagedSecretFilter("")
	if err != nil {
		return err
	}
	if !secrets.HasSecrets() && r.workspaceRules == nil {
		args := []string{"commit"}
		if amend {
			args = append(args, "--amend")
		}
		return r.Do(ctx, append(args, "-m", message)...)
	}
	return r.commitGuarded(ctx, secrets, r.workspaceRules, message, amend, false, "", false)
}

func CommitTeamState(ctx context.Context, dir string, keys *config.Keystore, author, message string) error {
	filter, err := keys.ManagedSecretFilter(dir)
	if err != nil {
		return err
	}
	return (Repository{Root: dir}).commitGuarded(ctx, filter, nil, message, false, true, author, true)
}

func (r Repository) commitGuarded(ctx context.Context, secrets config.SecretFilter, rules []string, message string, amend, skipEmpty bool, author string, teamProfiles bool) error {
	git := func(input []byte, args ...string) ([]byte, error) {
		return guardedGit(ctx, r.Root, input, args...).Output()
	}
	raw, err := git(nil, "diff", "--cached", "--raw", "--no-renames", "--no-abbrev", "-z")
	if err != nil {
		return workspaceGitError()
	}
	if len(raw) != 0 {
		fields := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
		if len(fields)%2 != 0 {
			return workspaceGitError()
		}
		var index bytes.Buffer
		for i := 0; i < len(fields); i += 2 {
			meta, name := strings.Fields(fields[i]), fields[i+1]
			if len(meta) != 5 {
				return workspaceGitError()
			}
			mode := meta[1]
			if mode == "000000" {
				continue
			}
			if rules != nil && (!allowedWorkspaceFile(name, rules) || mode != "100644" && mode != "100755") {
				return errors.New(i18n.T("workspace_git_excluded_staged", "Unstage excluded files before checkpointing the workspace."))
			}
			if secrets.Contains(name) {
				return protectedGitError()
			}
			profile := teamProfiles && filepath.Dir(name) == "agents" && filepath.Ext(name) == ".json"
			if (!profile && !secrets.HasSecrets()) || mode == "160000" {
				continue
			}
			data, err := git(nil, "cat-file", "blob", meta[3])
			if err != nil {
				return protectedGitError()
			}
			clean := data
			if profile && json.Valid(clean) {
				clean, _, err = config.StripAgentToolPolicy(clean)
				if err != nil {
					return err
				}
			}
			clean, err = secrets.RedactFile(clean, filepath.Ext(name) == ".json")
			if err != nil || secrets.Contains(string(clean)) {
				return protectedGitError()
			}
			if bytes.Equal(data, clean) {
				continue
			}
			if mode == "120000" {
				return protectedGitError()
			}
			id, err := git(clean, "hash-object", "-w", "--stdin")
			if err != nil {
				return protectedGitError()
			}
			index.WriteString(mode + " " + strings.TrimSpace(string(id)) + "\t" + name + "\x00")
		}
		if index.Len() != 0 {
			if _, err := git(index.Bytes(), "update-index", "-z", "--index-info"); err != nil {
				return workspaceGitError()
			}
		}
	}
	if skipEmpty {
		if changed, err := git(nil, "diff", "--cached", "--name-only", "-z"); err != nil || len(changed) == 0 {
			return err
		}
	}
	args := []string{}
	if author != "" {
		args = append(args, "-c", "user.name="+author, "-c", "user.email=harness@local")
	}
	args = append(args, "commit")
	if amend {
		args = append(args, "--amend")
	}
	out, err := guardedGit(ctx, r.Root, nil, append(args, "-m", secrets.Redact(message))...).CombinedOutput()
	if err != nil {
		return gitError(secrets.Redact(string(out)), err)
	}
	return nil
}

// CheckPush inspects reachable objects before sending a pinned commit.
func CheckPush(ctx context.Context, dir, revision string, keys *config.Keystore) error {
	secrets, err := keys.ManagedSecretFilter("")
	if err != nil || !secrets.HasSecrets() {
		return err
	}
	list, err := guardedGit(ctx, dir, nil, "rev-list", "--objects", "--no-object-names", revision).Output()
	if err != nil {
		return protectedGitError()
	}
	checkCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := guardedGit(checkCtx, dir, list, "cat-file", "--batch")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return protectedGitError()
	}
	r := bufio.NewReader(out)
	scan := func() error {
		for {
			line, err := r.ReadString('\n')
			if err == io.EOF && line == "" {
				return nil
			}
			fields := strings.Fields(line)
			if err != nil || len(fields) != 3 {
				return protectedGitError()
			}
			size, err := strconv.ParseInt(fields[2], 10, 64)
			if err != nil || size < 0 {
				return protectedGitError()
			}
			item := &io.LimitedReader{R: r, N: size}
			if fields[1] == "tree" {
				tree := bufio.NewReader(item)
				for {
					entry, err := tree.ReadString(0)
					if err == io.EOF && entry == "" {
						break
					}
					_, name, ok := strings.Cut(entry, " ")
					if err != nil || !ok || secrets.Contains(strings.TrimSuffix(name, "\x00")) {
						return protectedGitError()
					}
					if _, err := io.CopyN(io.Discard, tree, int64(len(fields[0])/2)); err != nil {
						return protectedGitError()
					}
				}
			} else if found, err := secrets.ContainsReader(item); err != nil || found {
				return protectedGitError()
			}
			if separator, err := r.ReadByte(); err != nil || separator != '\n' || item.N != 0 {
				return protectedGitError()
			}
		}
	}
	if err := scan(); err != nil {
		cancel()
		_ = cmd.Wait()
		return err
	}
	if err := cmd.Wait(); err != nil {
		return protectedGitError()
	}
	return nil
}
