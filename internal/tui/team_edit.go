package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/orchestrator"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

type teamEditDefaults struct {
	form                    *ideGitForm
	dir, identity, moveFrom string
	remote                  [2]gitrepo.RemoteSettings
	err                     error
}

func loadTeamEdit(paths *config.Paths, ks *config.Keystore, from, dir string, form *ideGitForm) teamEditDefaults {
	d := teamEditDefaults{dir: dir, form: form}
	if _, err := os.Lstat(dir); os.IsNotExist(err) && from != dir {
		d.moveFrom = from
		dir = from
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		d.err = fmt.Errorf("%s", uiText("team_directory_invalid"))
		return d
	}
	file := filepath.Join(dir, "README.md")
	if fi, e := os.Lstat(file); e == nil && (!fi.Mode().IsRegular() || fi.Size() > 1<<20) {
		d.err = fmt.Errorf("%s", uiText("team_edit_readme"))
		return d
	}
	raw, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		d.err = err
		return d
	}
	d.identity = string(raw)
	d.remote[0].URL, d.remote[0].Username = teamgit.TeamGitRemote(paths, ks, dir)
	if d.remote[0].URL == "" {
		d.remote[0].Username = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d.remote[1] = gitrepo.WorkspaceRemoteSettings(ctx, paths, ks, dir)
	if d.remote[1].URL == "" {
		d.remote[1].URL, _ = gitauth.ValidateRemoteURL(paths.LoadTeamSettingsAt(dir).WorkspaceRemote)
	}
	return d
}

func (p *teamPicker) populateEdit(d teamEditDefaults) tea.Cmd {
	if !p.editing || !p.pending || p.remotes[0] != d.form {
		return nil
	}
	p.pending = false
	if d.err != nil {
		p.problem = d.err.Error()
		return nil
	}
	p.folder.Blur()
	p.clearTokens()
	for i, f := range p.remotes {
		f.token = make([]byte, 0, 4096)
		f.fields[0].SetValue(d.remote[i].URL)
		f.fields[1].SetValue(d.remote[i].Username)
		f.fields[0].CursorEnd()
		f.fields[1].CursorEnd()
	}
	p.identity.CharLimit = max(4096, len(d.identity))
	p.identity.SetValue(d.identity)
	d.identity = p.identity.Value()
	d.form = nil
	p.original = d
	p.step = setupIdentity
	return p.focus()
}

func saveTeamEdit(o *orchestrator.Orchestrator, source config.TeamEntry, name string, old teamEditDefaults, next orchestrator.TeamSetup) error {
	defer clear(next.Team.PAT)
	defer clear(next.Workspace.PAT)
	dir, from := old.dir, config.ExpandPath(source.Path)
	gs := config.LoadGlobalSettings()
	index := -1
	for i, t := range gs.RegisteredTeams {
		if t.Path == source.Path && t.Name == source.Name {
			index = i
		}
	}
	if index < 0 {
		return os.ErrNotExist
	}
	if config.TeamConflict(gs.RegisteredTeams, name, dir, from) {
		return fmt.Errorf("%s", uiText("team_name_conflict"))
	}
	target := dir
	if old.moveFrom != "" {
		if old.moveFrom != from {
			return os.ErrInvalid
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			return os.ErrExist
		}
		dir = from
	}
	paths, ks := o.Paths.Snapshot(), o.Keystore
	changed := func(i int, r orchestrator.TeamRemote) bool {
		return r.URL != old.remote[i].URL || r.Username != old.remote[i].Username || len(bytes.TrimSpace(r.PAT)) > 0
	}
	team, workspace := changed(0, next.Team), changed(1, next.Workspace)
	if team || workspace {
		if ks.NeedsUnlock() {
			return config.ErrKeystoreLocked
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var checked teamgit.CheckedRemote
		if team {
			var err error
			checked, err = teamgit.CheckRemote(ctx, next.Team.URL)
			if err != nil {
				return err
			}
		}
		if workspace {
			r := next.Workspace
			if err := gitrepo.SetupWorkspaceRemote(ctx, paths, ks, dir, r.URL, r.Username, r.PAT); err != nil {
				return err
			}
		}
		if team {
			r := next.Team
			if r.URL == old.remote[0].URL && len(bytes.TrimSpace(r.PAT)) == 0 {
				key := "git_user_" + config.TeamTagForDir(dir)
				if r.Username == "" {
					if err := ks.Delete(key); err != nil {
						return err
					}
				} else if err := ks.Set(key, r.Username); err != nil {
					return err
				}
			} else if err := checked.Save(paths, ks, r.Username, r.PAT, dir); err != nil {
				return err
			}
		}
	}
	if old.identity != next.Identity {
		if err := config.AtomicWriteFile(filepath.Join(dir, "README.md"), []byte(next.Identity), 0600); err != nil {
			return err
		}
	}
	if name == source.Name && from == target {
		return nil
	}
	settings := paths.LoadTeamSettingsAt(dir)
	updated := settings
	updated.TeamName = name
	if err := paths.SaveTeamSettingsAt(dir, updated); err != nil {
		return err
	}
	gs.RegisteredTeams[index] = config.TeamEntry{Name: name, Path: target}
	if old.moveFrom != "" {
		if err := o.MoveTeamFolder(from, target, gs); err != nil {
			if _, statErr := os.Stat(from); statErr == nil {
				_ = paths.SaveTeamSettingsAt(from, settings)
			}
			return err
		}
		return nil
	}
	active := from != dir && paths.TeamDir() == from
	if active {
		gs.ActiveTeamDir = dir
	}
	if err := config.SaveGlobalSettings(gs); err != nil {
		_ = paths.SaveTeamSettingsAt(dir, settings)
		return err
	}
	if active {
		if err := o.SwitchTeam(dir, ""); err != nil {
			gs.RegisteredTeams[index] = source
			gs.ActiveTeamDir = from
			_ = config.SaveGlobalSettings(gs)
			_ = paths.SaveTeamSettingsAt(dir, settings)
			return err
		}
	}
	return nil
}
