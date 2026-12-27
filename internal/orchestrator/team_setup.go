package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

type TeamRemote struct {
	URL, Username string
	PAT           []byte
}

type TeamSetup struct {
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
		teamgit.InitTeamGitRepo(dir, o.Keystore, nil)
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
