/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package teamgit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/store"
	"github.com/rock-lab/fedlite/internal/termux"
)

var commitMu sync.Mutex

const defaultGitignore = `# 1. Ignore all files and folders in the root by default
/*
/.*

# 2. Whitelist .gitignore and allowed root files
!.gitignore
!/known_mcp_tools.json
!/session_names.json
!/team_settings.json
!/README.md

# 3. Whitelist only the 3 permitted root folders
!/agents/
!/sessions/
!/nomem_sessions/

# 4. Inside permitted folders, ignore all files by default
agents/**
sessions/**
nomem_sessions/**

# 5. Allow directory traversal into subdirectories
!agents/**/
!sessions/**/
!nomem_sessions/**/

# 6. Exclusively allow .json and .md files at any depth
!agents/**/*.json
!agents/**/*.md
!sessions/**/*.json
!sessions/**/*.md
!nomem_sessions/**/*.json
!nomem_sessions/**/*.md

# 7. Strictly ignore hidden files, venvs, databases, and caches
.*
**/.*
!.gitignore
*.db*
**/venv/
**/.venv/
**/__pycache__/
`

// InitTeamGitRepo prepares the local repository and reports whether an
// existing repository is eligible for a background pull.
func InitTeamGitRepo(teamDir string, ks *config.Keystore, db *store.DB) bool {
	commitMu.Lock()
	defer commitMu.Unlock()

	// Git is optional at startup. Explicit save and sync retry with diagnostics.
	existing, _ := ensureTeamRepo(teamDir, ks, db)
	return existing
}

// Caller holds commitMu. Never stage files if creating the ignore list or
// initializing the team repository failed (Git could find a parent repo).
func ensureTeamRepo(teamDir string, ks *config.Keystore, db *store.DB) (bool, error) {
	if err := os.MkdirAll(teamDir, 0755); err != nil {
		return false, err
	}
	giPath := filepath.Join(teamDir, ".gitignore")
	if _, err := os.Stat(giPath); os.IsNotExist(err) {
		if err := os.WriteFile(giPath, []byte(defaultGitignore), 0644); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	dotGit := filepath.Join(teamDir, ".git")
	if _, err := os.Stat(dotGit); !os.IsNotExist(err) {
		return err == nil, err
	}
	if out, err := runGit(teamDir, nil, "init"); err != nil {
		// Only init runs before any remote or credentials are supplied.
		return false, fmt.Errorf("git init: %w %s", err, strings.TrimSpace(out))
	}
	if _, err := os.Stat(dotGit); err != nil {
		return false, fmt.Errorf("git init: %w", err)
	}
	for _, pair := range [][2]string{{"user.name", "FED-LITE"}, {"user.email", "harness@local"}} {
		if _, err := runGit(teamDir, nil, "config", pair[0], pair[1]); err != nil {
			return false, fmt.Errorf("git config %s: %w", pair[0], err)
		}
	}
	if db != nil {
		_ = db.FlushWAL()
	}
	if _, err := runGit(teamDir, nil, "add", "."); err != nil {
		return false, fmt.Errorf("git add: %w", err)
	}
	return false, gitrepo.CommitTeamState(context.Background(), teamDir, ks, "FED-LITE", "Initial baseline state")
}

func runGit(dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	termux.PrepareGit(ctx, cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TeamGitRemote(paths *config.Paths, ks *config.Keystore, teamDir string) (remoteURL, username string) {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	ts := paths.LoadTeamSettingsAt(teamDir)
	remoteURL = strings.TrimSpace(ts.RemoteURL)
	if remoteURL == "" {
		if _, err := os.Stat(filepath.Join(teamDir, ".git")); err == nil {
			if out, err := runGit(teamDir, nil, "config", "--local", "--get", "remote.origin.url"); err == nil {
				remoteURL = strings.TrimSpace(out)
			}
		}
	}

	tag := config.TeamTagForDir(teamDir)
	if ks != nil && !ks.NeedsUnlock() {
		username, _ = ks.Get("git_user_" + tag)
	}
	remoteURL, _ = gitauth.ValidateRemoteURL(remoteURL)
	return remoteURL, username
}

// CheckedRemote binds a preflight to the exact URL before a multi-field
// form makes any changes. Transfers always perform their own fresh check.
type CheckedRemote struct{ url string }

func CheckRemote(ctx context.Context, raw string) (CheckedRemote, error) {
	target := strings.TrimSpace(raw)
	if target != "" {
		if err := gitauth.CheckRepositoryAccess(ctx, target, false); err != nil {
			return CheckedRemote{}, err
		}
	}
	return CheckedRemote{target}, nil
}

func SaveTeamGitRemote(paths *config.Paths, ks *config.Keystore, remoteURL, username string, token []byte, teamDir string) error {
	defer clear(token)
	if ks != nil && ks.NeedsUnlock() {
		return config.ErrKeystoreLocked
	}
	remote, err := CheckRemote(context.Background(), remoteURL)
	if err != nil {
		return err
	}
	return remote.Save(paths, ks, username, token, teamDir)
}

func (r CheckedRemote) Save(paths *config.Paths, ks *config.Keystore, username string, token []byte, teamDir string) error {
	defer clear(token)
	if ks != nil && ks.NeedsUnlock() {
		return config.ErrKeystoreLocked
	}
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	cleanURL := r.url
	if cleanURL != "" {
		commitMu.Lock()
		defer commitMu.Unlock()
		if _, err := ensureTeamRepo(teamDir, ks, nil); err != nil {
			return err
		}
		out, err := runGit(teamDir, nil, "remote")
		if err != nil {
			return fmt.Errorf("git remote: %w", err)
		}
		action := "add"
		for _, name := range strings.Fields(out) {
			if name == "origin" {
				action = "set-url"
				break
			}
		}
		if _, err = runGit(teamDir, nil, "remote", action, "origin", cleanURL); err != nil {
			return fmt.Errorf("git remote %s: %w", action, err)
		}
	}
	ts := paths.LoadTeamSettingsAt(teamDir)
	ts.RemoteURL = cleanURL
	if err := paths.SaveTeamSettingsAt(teamDir, ts); err != nil {
		return err
	}

	tag := config.TeamTagForDir(teamDir)
	if ks != nil && !ks.NeedsUnlock() {
		if strings.TrimSpace(username) != "" {
			if err := ks.Set("git_user_"+tag, strings.TrimSpace(username)); err != nil {
				return err
			}
		} else {
			_ = ks.Delete("git_user_" + tag)
		}
		if err := gitauth.SaveToken(ks, "git_pat_"+tag, cleanURL, token); err != nil {
			return err
		}
	}
	return nil
}

func hasUnmergedIndex(dir string) bool {
	out, err := runGit(dir, nil, "status", "--porcelain")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		code := line[:2]
		if strings.Contains(code, "U") || code == "AA" || code == "DD" {
			return true
		}
	}
	return false
}

func SyncTeamRemote(paths *config.Paths, ks *config.Keystore, db *store.DB, action, teamDir string, onAlert func(string)) (bool, string) {
	return SyncTeamRemoteContext(context.Background(), paths, ks, db, action, teamDir, onAlert)
}

func SyncTeamRemoteContext(ctx context.Context, paths *config.Paths, ks *config.Keystore, db *store.DB, action, teamDir string, onAlert func(string)) (bool, string) {
	ok, msg, _ := SyncWithConflict(ctx, paths, ks, db, action, teamDir, onAlert, nil)
	return ok, msg
}

// Conflict binds a choice to the exact team, branch and two revisions seen
// by the failed merge. Never use a later selection or an unchecked FETCH_HEAD.
type Conflict struct {
	Dir, Branch, Local, Remote string
	url                        string
}

func snapshotConflict(dir, url string) *Conflict {
	read := func(args ...string) string {
		out, err := runGit(dir, nil, args...)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	branch := read("symbolic-ref", "--quiet", "--short", "HEAD")
	local := read("rev-parse", "--verify", "HEAD")
	remote := read("rev-parse", "--verify", "FETCH_HEAD")
	if branch == "" || local == "" || remote == "" {
		return nil
	}
	return &Conflict{Dir: dir, Branch: branch, Local: local, Remote: remote, url: url}
}

func (c *Conflict) unchanged() bool {
	current := snapshotConflict(c.Dir, c.url)
	status, err := runGit(c.Dir, nil, "status", "--porcelain")
	return current != nil && *current == *c && err == nil && strings.TrimSpace(status) == ""
}

func staleConflict() string {
	return i18n.T("team_git_stale", "Team Git state changed. Run /team sync again.")
}

func SyncWithConflict(ctx context.Context, paths *config.Paths, ks *config.Keystore, db *store.DB, action, teamDir string, onAlert func(string), expected *Conflict) (bool, string, *Conflict) {
	commitMu.Lock()
	defer commitMu.Unlock()
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	return syncWithConflictLocked(ctx, paths, ks, db, action, teamDir, onAlert, expected)
}

func syncWithConflictLocked(ctx context.Context, paths *config.Paths, ks *config.Keystore, db *store.DB, action, dir string, onAlert func(string), expected *Conflict) (bool, string, *Conflict) {
	ok, detail := syncTeamRemote(ctx, paths, ks, db, action, dir, onAlert, expected)
	if !ok && detail == "CONFLICT" && !hasUnmergedIndex(dir) {
		url, _ := TeamGitRemote(paths, ks, dir)
		return false, detail, snapshotConflict(dir, url)
	}
	return ok, detail, nil
}

// syncTeamRemote runs under commitMu. Cancellation stops remote transfers
// while any local Git operation already in progress is allowed to finish.
func syncTeamRemote(ctx context.Context, paths *config.Paths, ks *config.Keystore, db *store.DB, action, teamDir string, onAlert func(string), expected *Conflict) (bool, string) {
	if err := ctx.Err(); err != nil {
		return false, err.Error()
	}
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	remoteURL, username := TeamGitRemote(paths, ks, teamDir)
	if remoteURL == "" {
		return false, "Remote URL not configured."
	}
	if ks == nil || ks.NeedsUnlock() {
		return false, config.ErrKeystoreLocked.Error()
	}
	resolving := expected != nil && (action == "force-push" || action == "hard-reset-remote")
	if expected != nil && (expected.Dir != teamDir || expected.url != remoteURL || (resolving && !expected.unchanged())) {
		return false, staleConflict()
	}
	if _, err := os.Stat(filepath.Join(teamDir, ".git")); err != nil {
		if expected != nil {
			return false, staleConflict()
		}
		if !os.IsNotExist(err) {
			return false, err.Error()
		}
		if _, err := ensureTeamRepo(teamDir, ks, db); err != nil {
			return false, err.Error()
		}
	}
	if hasUnmergedIndex(teamDir) {
		return false, "CONFLICT"
	}

	if db != nil {
		_ = db.FlushWAL()
	}
	if st, err := runGit(teamDir, nil, "status", "--porcelain"); err != nil {
		return false, err.Error()
	} else if strings.TrimSpace(st) != "" {
		if resolving {
			return false, staleConflict()
		}
		if _, err := runGit(teamDir, nil, "add", "."); err != nil {
			return false, err.Error()
		}
		if err := gitrepo.CommitTeamState(ctx, teamDir, ks, "FED-LITE", "Auto-commit before remote sync"); err != nil {
			return false, err.Error()
		}
	}

	branch := "main"
	if brOut, err := runGit(teamDir, nil, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		if b := strings.TrimSpace(brOut); b != "" && b != "HEAD" {
			branch = b
		}
	}

	runRemote := func(args []string, refspec string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		if err := gitauth.CheckRepositoryAccess(ctx, remoteURL, false); err != nil {
			if onAlert != nil && ctx.Err() == nil {
				onAlert(err.Error())
			}
			return "", err
		}
		pat, err := gitauth.GetToken(ks, "git_pat_"+config.TeamTagForDir(teamDir), remoteURL)
		defer clear(pat)
		if err != nil || len(pat) == 0 {
			return "", fmt.Errorf("%s", i18n.T("git_token_missing", "Git token is unavailable in the keyring."))
		}
		return gitauth.RunRemote(ctx, teamDir, remoteURL, username, pat, func() {
			if onAlert != nil {
				onAlert(gitauth.CompromisedMessage())
			}
		}, args, refspec)
	}
	fetch := func() (string, error) { return runRemote([]string{"fetch"}, branch) }
	pushAttempted := false
	push := func(force bool) (string, error) {
		head, err := runGit(teamDir, nil, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return "", err
		}
		head = strings.TrimSpace(head)
		if err := gitrepo.CheckPush(ctx, teamDir, head, ks); err != nil {
			if onAlert != nil {
				onAlert(err.Error())
			}
			return "", err
		}
		args := []string{"push", "--no-follow-tags", "--recurse-submodules=no"}
		if force && expected != nil {
			if head != expected.Local || branch != expected.Branch {
				return "", fmt.Errorf("%s", staleConflict())
			}
			args = append(args, "--force-with-lease=refs/heads/"+branch+":"+expected.Remote)
		} else if force {
			args = append(args, "--force")
		}
		pushAttempted = true
		return runRemote(args, head+":refs/heads/"+branch)
	}
	failure := func(out string, err error) (bool, string) {
		if out == "" {
			out = err.Error()
		}
		return false, out
	}

	// Merge only after a successful fetch. A transport or policy failure
	// is not evidence of divergent history and must never suggest a reset.
	merge := func() (bool, string) {
		out, err := runGit(teamDir, nil, "-c", "user.name=FED-LITE", "-c", "user.email=harness@local", "merge", "--no-edit", "FETCH_HEAD")
		if hasUnmergedIndex(teamDir) {
			if detail, abortErr := runGit(teamDir, nil, "merge", "--abort"); abortErr != nil {
				return failure(detail, abortErr)
			}
			return false, "CONFLICT"
		}
		if err != nil {
			// Two independently initialized teams have no merge base. Git
			// refuses the merge without leaving unmerged index entries.
			_, baseErr := runGit(teamDir, nil, "merge-base", "HEAD", "FETCH_HEAD")
			if status, ok := baseErr.(*exec.ExitError); ok && status.ExitCode() == 1 {
				return false, "CONFLICT"
			}
			return failure(out, err)
		}
		return true, "Merged successfully."
	}
	switch action {
	case "pull", "auto-merge":
		if out, err := fetch(); err != nil {
			return failure(out, err)
		}
		return merge()
	case "push", "sync":
		out, err := push(false)
		if err == nil {
			if action == "push" {
				return true, "Pushed successfully."
			}
			return true, "Synchronized successfully."
		}
		if !pushAttempted || ctx.Err() != nil || err == gitauth.PublicTeam || err == gitauth.UnknownTeam {
			return failure(out, err)
		}
		if detail, fetchErr := fetch(); fetchErr != nil {
			return failure(detail, fetchErr)
		}
		_, ancestorErr := runGit(teamDir, nil, "merge-base", "--is-ancestor", "FETCH_HEAD", "HEAD")
		// Git returns 1 only when the remote contains commits we lack.
		if status, ok := ancestorErr.(*exec.ExitError); !ok || status.ExitCode() != 1 {
			return failure(out, err)
		}
		if ok, detail := merge(); !ok {
			return false, detail
		}
		if detail, pushErr := push(false); pushErr != nil {
			return failure(detail, pushErr)
		}
		return true, "Synchronized successfully."
	case "force-push":
		if out, err := push(true); err != nil {
			return failure(out, err)
		}
		return true, "Force pushed successfully."
	case "hard-reset-remote":
		if out, err := fetch(); err != nil {
			return failure(out, err)
		}
		target := "FETCH_HEAD"
		if expected != nil {
			if ctx.Err() != nil || !expected.unchanged() {
				return false, staleConflict()
			}
			target = expected.Remote
		}
		if out, err := runGit(teamDir, nil, "reset", "--hard", target); err != nil {
			return failure(out, err)
		}
		return true, "Reset to remote state successfully."
	default:
		return false, "Unknown action: " + action
	}
}

// AutoCommitState saves completed work locally even if shutdown has cancelled
// the subsequent remote sync. The caller owns the lifetime of this operation.
func AutoCommitState(ctx context.Context, paths *config.Paths, ks *config.Keystore, db *store.DB, teamDir, message string, onAlert func(string)) (conflict *Conflict) {
	commitMu.Lock()
	defer commitMu.Unlock()

	if _, err := os.Stat(filepath.Join(teamDir, ".git")); err != nil {
		return
	}
	if db != nil {
		_ = db.FlushWAL()
	}
	st, err := runGit(teamDir, nil, "status", "--porcelain")
	if err != nil || strings.TrimSpace(st) == "" || hasUnmergedIndex(teamDir) {
		return
	}
	if _, err := runGit(teamDir, nil, "add", "."); err != nil {
		return
	}
	if err := gitrepo.CommitTeamState(context.Background(), teamDir, ks, "Fedlight", message); err != nil {
		if onAlert != nil {
			onAlert(err.Error())
		}
		return
	}
	_, _, conflict = syncWithConflictLocked(ctx, paths, ks, db, "sync", teamDir, onAlert, nil)
	return
}

func Rollback(paths *config.Paths, ks *config.Keystore, db *store.DB, stepsOrTarget string, onAlert func(string)) (string, error) {
	commitMu.Lock()
	defer commitMu.Unlock()

	teamDir := paths.TeamDir()
	if _, err := os.Stat(filepath.Join(teamDir, ".git")); os.IsNotExist(err) {
		return "", fmt.Errorf("git repository not initialized in %s", teamDir)
	}
	target := strings.TrimSpace(stepsOrTarget)
	if target == "" {
		target = "1"
	}
	isDigits := true
	for _, r := range target {
		if r < '0' || r > '9' {
			isDigits = false
			break
		}
	}
	if isDigits {
		target = "HEAD~" + target
	}

	if db != nil {
		_ = db.FlushWAL()
	}
	if out, err := runGit(teamDir, nil, "reset", "--hard", target); err != nil {
		return "", fmt.Errorf("rollback failed: %s (%v)", strings.TrimSpace(out), err)
	}
	_, _ = syncTeamRemote(context.Background(), paths, ks, db, "force-push", teamDir, onAlert, nil)
	return target, nil
}
