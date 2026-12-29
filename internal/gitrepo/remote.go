package gitrepo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/i18n"
)

type RemoteSettings struct {
	URL, Username string
	HasPAT        bool
}

type credentials struct {
	URL, Username string
	PAT           config.SecretBytes
}

func (r Repository) originURL(ctx context.Context) string {
	value, _, err := r.run(ctx, "config", "--local", "--get", "remote.origin.url")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func (r Repository) remoteURL(ctx context.Context) string {
	clean, _ := gitauth.ValidateRemoteURL(r.originURL(ctx))
	return clean
}

func (r Repository) credentialKey() string {
	return fmt.Sprintf("git_repo_%x", sha256.Sum256([]byte(r.CommonDir)))
}

func (r Repository) readCredentials(ks *config.Keystore) (credentials, error) {
	raw, err := ks.GetSecret(r.credentialKey())
	defer clear(raw)
	if errors.Is(err, config.ErrSecretNotFound) {
		return credentials{}, nil
	}
	if err != nil {
		return credentials{}, err
	}
	var c credentials
	err = json.Unmarshal(raw, &c)
	if err != nil {
		clear(c.PAT)
	}
	return c, err
}

func (r Repository) RemoteSettings(ctx context.Context, ks *config.Keystore) (RemoteSettings, error) {
	target := r.remoteURL(ctx)
	c, err := r.readCredentials(ks)
	defer clear(c.PAT)
	if c.URL != target {
		c = credentials{}
	}
	return RemoteSettings{URL: target, Username: c.Username, HasPAT: len(c.PAT) != 0}, err
}

// The IDE can open a registered team directory directly, including
// through a symlink. Its Git panel must enforce the same privacy rule.
func (r Repository) isTeamRoot() bool { return r.matchesRegisteredRoot(false) }

// ManagedRemote limits UI masking to the three FEDERaiDE repositories.
// A separate Git project nested in a workspace has its own root.
func (r Repository) ManagedRemote() bool { return r.matchesRegisteredRoot(true) }

func (r Repository) matchesRegisteredRoot(includeRelated bool) bool {
	root, err := os.Stat(r.Root)
	if err != nil {
		return false
	}
	same := func(dir string) bool {
		st, err := os.Stat(dir)
		return err == nil && os.SameFile(st, root)
	}
	matches := func(dir string) bool {
		if dir == "" {
			return false
		}
		dir = config.ExpandPath(dir)
		return same(dir) || includeRelated && (same(config.WorkspaceForTeam(dir)) || same(config.RelayDirForTeam(dir)))
	}
	gs := config.LoadGlobalSettings()
	if matches(gs.ActiveTeamDir) || matches(config.DefaultTeamDir()) {
		return true
	}
	for _, entry := range gs.RegisteredTeams {
		if matches(entry.Path) {
			return true
		}
	}
	return false
}

func (r Repository) SaveRemote(ctx context.Context, ks *config.Keystore, rawURL, username string, token []byte, clearPAT bool) error {
	defer clear(token)
	target, err := gitauth.ValidateRemoteURL(rawURL)
	if err != nil {
		return err
	}
	if r.isTeamRoot() {
		if err := gitauth.CheckRepositoryAccess(ctx, target, false); err != nil {
			return err
		}
	}
	username = strings.TrimSpace(username)
	pat := bytes.TrimSpace(token)
	if strings.ContainsFunc(username, unicode.IsControl) || bytes.ContainsFunc(pat, unicode.IsControl) {
		return errors.New(i18n.T("ide_git_invalid_credential", "Enter the Git username and token on single lines."))
	}
	old, err := r.readCredentials(ks)
	defer clear(old.PAT)
	if err != nil {
		return err
	}
	if len(pat) == 0 && !clearPAT && old.URL == target {
		pat = old.PAT
	}
	c := credentials{URL: target, Username: username, PAT: pat}
	if err := storeCredentials(ks, r.credentialKey(), c); err != nil {
		return err
	}
	clear(token)

	if prior := r.originURL(ctx); prior != target {
		if prior == "" {
			err = r.Do(ctx, "remote", "add", "origin", target)
		} else {
			err = r.Do(ctx, "remote", "set-url", "origin", target)
		}
		if err != nil {
			if old.URL == "" {
				_ = ks.Delete(r.credentialKey())
			} else {
				_ = storeCredentials(ks, r.credentialKey(), old)
			}
			return err
		}
	}
	return nil
}

func storeCredentials(ks *config.Keystore, key string, c credentials) error {
	metadata, err := json.Marshal(struct{ URL, Username string }{c.URL, c.Username})
	if err != nil {
		return err
	}
	quoted := config.QuoteSecret(c.PAT)
	defer clear(quoted)
	raw := make([]byte, 0, len(metadata)+len(quoted)+7)
	raw = append(raw, metadata[:len(metadata)-1]...)
	raw = append(raw, ",\"PAT\":"...)
	raw = append(raw, quoted...)
	raw = append(raw, '}')
	defer clear(raw)
	return ks.SetSecret(key, raw)
}

func (r Repository) Sync(ctx context.Context, ks *config.Keystore, action, expectedURL, expectedBranch string, onCompromised func()) error {
	target, err := gitauth.ValidateRemoteURL(r.originURL(ctx))
	if err != nil {
		return err
	}
	if target != expectedURL {
		return errors.New(i18n.T("ide_git_remote_changed", "The origin changed. Rescan before running a remote operation."))
	}
	var branch string
	if action == "pull" || action == "push" {
		value, err := r.read(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil {
			return errors.New(i18n.T("ide_git_branch_required", "Switch to a local branch before pulling or pushing."))
		}
		branch = strings.TrimSpace(value)
		if branch != expectedBranch {
			return errors.New(i18n.T("ide_git_branch_changed", "The current branch changed. Rescan before pulling or pushing."))
		}
	}
	team := r.isTeamRoot()
	remote := func(args []string, trailing ...string) error {
		if team {
			if err := gitauth.CheckRepositoryAccess(ctx, target, false); err != nil {
				return err
			}
		}
		ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		auth, err := r.readCredentials(ks)
		defer clear(auth.PAT)
		if err != nil {
			return err
		}
		if auth.URL != target {
			clear(auth.PAT)
			auth = credentials{}
		}
		out, err := gitauth.RunRemote(ctx, r.Root, target, auth.Username, auth.PAT, onCompromised, args, trailing...)
		if err != nil {
			// Anonymous Git diagnostics can include the complete remote URL.
			if out != "" && r.ManagedRemote() {
				return err
			}
			return gitError(out, err)
		}
		return nil
	}
	switch action {
	case "fetch":
		return remote([]string{"fetch", "--tags"}, "+refs/heads/*:refs/remotes/origin/*")
	case "pull":
		ref := "refs/remotes/origin/" + branch
		if err := remote([]string{"fetch"}, "+refs/heads/"+branch+":"+ref); err != nil {
			return err
		}
		active, err := r.read(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil || strings.TrimSpace(active) != branch {
			return errors.New(i18n.T("ide_git_branch_changed", "The current branch changed. Rescan before pulling or pushing."))
		}
		return r.Do(ctx, "merge", "--ff-only", ref)
	case "push":
		id, err := r.read(ctx, "rev-parse", "--verify", "refs/heads/"+branch)
		if err != nil {
			return err
		}
		id = strings.TrimSpace(id)
		if err := CheckPush(ctx, r.Root, id, ks); err != nil {
			return err
		}
		if err := remote([]string{"push", "--no-follow-tags", "--recurse-submodules=no"}, id+":refs/heads/"+branch); err != nil {
			return err
		}
		return r.Do(ctx, "update-ref", "refs/remotes/origin/"+branch, id)
	}
	return errors.New(i18n.T("ide_git_invalid_sync", "Choose fetch, pull, or push."))
}
