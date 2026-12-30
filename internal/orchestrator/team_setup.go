package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/internal/termux"
)

type TeamRemote struct {
	URL, Username string
	PAT           []byte
}

type TeamSetup struct {
	Restore         bool
	Identity        string
	Team, Workspace TeamRemote
}

// CreateTeamWithSetup consumes both PAT buffers, including on validation failure.
func (o *Orchestrator) CreateTeamWithSetup(dir, name string, setup TeamSetup) error {
	defer clear(setup.Team.PAT)
	defer clear(setup.Workspace.PAT)
	return o.switchTeam(dir, name, true, &setup)
}

// Prepare the selected directory before switching sessions or publishing its
// manifest. Blank options leave existing files and configuration untouched.
func (o *Orchestrator) prepareTeam(dir string, s *TeamSetup) error {
	for _, url := range []string{s.Team.URL, s.Workspace.URL} {
		if url != "" {
			if _, err := gitauth.ValidateRemoteURL(url); err != nil {
				return err
			}
		}
	}
	checked, err := teamgit.CheckRemote(context.Background(), s.Team.URL)
	if err != nil {
		return err
	}
	if s.Restore {
		if o.Keystore.NeedsUnlock() {
			return config.ErrKeystoreLocked
		}
		if err := o.restoreTeamFiles(dir, s.Team); err != nil {
			return err
		}
		// The repository owns the statement of purpose.
		s.Identity = ""
	}
	readme := filepath.Join(dir, "README.md")
	if s.Identity != "" {
		if _, err := os.Lstat(readme); err == nil {
			return errors.New(i18n.T("team_readme_exists", "README.md already exists. Leave the identity blank to keep it."))
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if r := s.Team; r.URL != "" {
		if err := checked.Save(o.Paths, o.Keystore, r.Username, r.PAT, dir); err != nil {
			return err
		}
	}
	if r := s.Workspace; r.URL != "" {
		if err := gitrepo.SetupWorkspaceRemote(context.Background(), o.Paths, o.Keystore, dir, r.URL, r.Username, r.PAT); err != nil {
			return err
		}
	}
	if s.Identity != "" {
		f, err := os.OpenFile(readme, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, err = f.WriteString(s.Identity)
		return errors.Join(err, f.Close())
	}
	return nil
}

// Restore before switching databases or registering the destination. A clone
// already has its own history and must not receive a new local baseline.
func (o *Orchestrator) restoreTeamFiles(dir string, r TeamRemote) error {
	failed := errors.New(i18n.T("team_restore_failed", "Restore failed. Check Git, the team URL, credentials and connection."))
	if r.URL == "" {
		return failed
	}
	if fi, err := os.Lstat(dir); err == nil {
		entries, e := os.ReadDir(dir)
		if !fi.IsDir() || e != nil || len(entries) != 0 {
			return errors.New(i18n.T("team_restore_folder", "Restore requires a new or empty team folder."))
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, err := gitauth.RunRemote(ctx, filepath.Dir(dir), r.URL, r.Username, bytes.Clone(r.PAT), func() { o.alertFn()(gitauth.CompromisedMessage()) }, []string{"clone"}, dir)
	if err != nil {
		return failed
	}
	repo, err := gitrepo.Open(ctx, dir, false)
	if err != nil || repo.Do(ctx, "remote", "set-url", "origin", r.URL) != nil {
		return failed
	}
	if repo.Do(ctx, "rev-parse", "--verify", "HEAD") == nil {
		return nil
	}
	// Some hosts leave HEAD pointing to an uncreated default branch.
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "for-each-ref", "--format=%(refname:strip=3)", "refs/remotes/origin/")
	termux.PrepareGit(ctx, cmd)
	refs, err := cmd.Output()
	if err != nil {
		return failed
	}
	branches := strings.Fields(string(refs))
	if len(branches) == 0 {
		return nil
	}
	if len(branches) != 1 || strings.HasPrefix(branches[0], "-") || repo.Do(ctx, "checkout", "-b", branches[0], "--track", "refs/remotes/origin/"+branches[0]) != nil {
		return errors.New(i18n.T("team_restore_branch", "Check the default branch on your Git host before restoring into a new folder."))
	}
	return nil
}
