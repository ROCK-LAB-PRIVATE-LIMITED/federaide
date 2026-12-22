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

	_ = os.MkdirAll(teamDir, 0o755)
	giPath := filepath.Join(teamDir, ".gitignore")
	if _, err := os.Stat(giPath); os.IsNotExist(err) {
		_ = os.WriteFile(giPath, []byte(defaultGitignore), 0o644)
	}

	if _, err := os.Stat(filepath.Join(teamDir, ".git")); !os.IsNotExist(err) {
		return err == nil
	}
	runGit(teamDir, nil, "init")
	runGit(teamDir, nil, "config", "user.name", "FED-LITE")
	runGit(teamDir, nil, "config", "user.email", "harness@local")
	if db != nil {
		_ = db.FlushWAL()
	}
	runGit(teamDir, nil, "add", ".")
	_ = gitrepo.CommitTeamState(context.Background(), teamDir, ks, "FED-LITE", "Initial baseline state")
	return false
}

func runGit(dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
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

func SaveTeamGitCredentials(paths *config.Paths, ks *config.Keystore, remoteURL, username, pat, teamDir string) error {
	token := []byte(pat)
	defer clear(token)
	return SaveTeamGitRemote(paths, ks, remoteURL, username, token, teamDir)
}

func SaveTeamGitRemote(paths *config.Paths, ks *config.Keystore, remoteURL, username string, token []byte, teamDir string) error {
	defer clear(token)
	if ks != nil && ks.NeedsUnlock() {
		return config.ErrKeystoreLocked
	}
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	cleanURL := strings.TrimSpace(remoteURL)
	if cleanURL != "" {
		var err error
		cleanURL, err = gitauth.ValidateRemoteURL(cleanURL)
		if err != nil {
			return err
		}
	}
	ts := paths.LoadTeamSettingsAt(teamDir)
	ts.RemoteURL = cleanURL
	if err := paths.SaveTeamSettingsAt(teamDir, ts); err != nil {
		return err
	}

	if _, err := os.Stat(filepath.Join(teamDir, ".git")); err == nil && cleanURL != "" {
		out, _ := runGit(teamDir, nil, "remote")
		hasOrigin := false
		for _, r := range strings.Fields(out) {
			if r == "origin" {
				hasOrigin = true
				break
			}
		}
		if hasOrigin {
			_, _ = runGit(teamDir, nil, "remote", "set-url", "origin", cleanURL)
		} else {
			_, _ = runGit(teamDir, nil, "remote", "add", "origin", cleanURL)
		}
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
	commitMu.Lock()
	defer commitMu.Unlock()
	return syncTeamRemote(ctx, paths, ks, db, action, teamDir, onAlert)
}

// syncTeamRemote runs under commitMu. Cancellation stops remote transfers
// while any local Git operation already in progress is allowed to finish.
func syncTeamRemote(ctx context.Context, paths *config.Paths, ks *config.Keystore, db *store.DB, action, teamDir string, onAlert func(string)) (bool, string) {
	if err := ctx.Err(); err != nil {
		return false, err.Error()
	}
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	if _, err := os.Stat(filepath.Join(teamDir, ".git")); os.IsNotExist(err) {
		return false, "Git repository not initialized."
	}

	remoteURL, username := TeamGitRemote(paths, ks, teamDir)
	if remoteURL == "" {
		return false, "Remote URL not configured."
	}
	if ks == nil || ks.NeedsUnlock() {
		return false, config.ErrKeystoreLocked.Error()
	}
	if hasUnmergedIndex(teamDir) {
		return false, "CONFLICT"
	}

	if db != nil {
		_ = db.FlushWAL()
	}
	if st, err := runGit(teamDir, nil, "status", "--porcelain"); err == nil && strings.TrimSpace(st) != "" && !hasUnmergedIndex(teamDir) {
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
		if force {
			args = append(args, "--force")
		}
		return runRemote(args, head+":refs/heads/"+branch)
	}
	merge := func() bool {
		_, err := runGit(teamDir, nil, "-c", "user.name=FED-LITE", "-c", "user.email=harness@local", "merge", "--no-edit", "FETCH_HEAD")
		return err == nil && !hasUnmergedIndex(teamDir)
	}
	failure := func(out string, err error) (bool, string) {
		if out == "" {
			out = err.Error()
		}
		return false, out
	}

	switch action {
	case "pull", "auto-merge":
		if out, err := fetch(); err != nil {
			return failure(out, err)
		}
		if merge() {
			return true, "Merged successfully."
		}
		_, _ = runGit(teamDir, nil, "merge", "--abort")
	case "push":
		if _, err := push(false); err == nil {
			return true, "Pushed successfully."
		}
	case "force-push":
		if out, err := push(true); err != nil {
			return failure(out, err)
		}
		return true, "Force pushed successfully."
	case "hard-reset-remote":
		if out, err := fetch(); err != nil {
			return failure(out, err)
		}
		if out, err := runGit(teamDir, nil, "reset", "--hard", "FETCH_HEAD"); err != nil {
			return failure(out, err)
		}
		return true, "Reset to remote state successfully."
	case "sync":
		if _, err := push(false); err == nil {
			return true, "Synchronized successfully."
		}
		if out, err := fetch(); err != nil {
			return failure(out, err)
		}
		if merge() {
			if _, err := push(false); err == nil {
				return true, "Synchronized successfully."
			}
		}
		_, _ = runGit(teamDir, nil, "merge", "--abort")
	default:
		return false, "Unknown action: " + action
	}
	return false, "CONFLICT"
}

// AutoCommitState saves completed work locally even if shutdown has cancelled
// the subsequent remote sync. The caller owns the lifetime of this operation.
func AutoCommitState(ctx context.Context, paths *config.Paths, ks *config.Keystore, db *store.DB, teamDir, message string, onAlert func(string)) {
	commitMu.Lock()
	defer commitMu.Unlock()

	if _, err := os.Stat(filepath.Join(teamDir, ".git")); err != nil {
		return
	}
	if db != nil {
		_ = db.FlushWAL()
	}
	st, err := runGit(teamDir, nil, "status", "--porcelain")
	if err != nil || strings.TrimSpace(st) == "" {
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
	_, _ = syncTeamRemote(ctx, paths, ks, db, "sync", teamDir, onAlert)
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
	_, _ = syncTeamRemote(context.Background(), paths, ks, db, "force-push", teamDir, onAlert)
	return target, nil
}
