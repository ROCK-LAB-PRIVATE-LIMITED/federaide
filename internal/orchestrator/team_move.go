package orchestrator

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

// MoveTeamFolder is for a new destination only. Existing folders use the
// separate rebind flow and never inherit the source team's local credentials.
func (o *Orchestrator) MoveTeamFolder(from, to string, gs config.GlobalSettings) error {
	o.chatLock.Lock()
	defer o.chatLock.Unlock()
	active := o.Paths.TeamDir() == from
	if o.closed || active && o.IsBusy() {
		return errors.New(i18n.T("team_move_busy", "Wait for the team to finish working before moving its folder."))
	}
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !info.IsDir() || insideTeam(from, config.SysDir()) || insideTeam(from, to) || insideTeam(from, config.WorkspaceForTeam(from)) {
		return os.ErrInvalid
	}
	if _, err := os.Lstat(to); err == nil {
		return os.ErrExist
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
		return err
	}
	gs.BindMovedTeam(from, to)
	if active {
		gs.ActiveTeamDir = to
		o.stopBackgroundChats()
		o.stopTeamGit()
		defer o.startTeamGit()
	}
	closeDB := func() error {
		if !active {
			return nil
		}
		err := o.DB.Close()
		if o.Memory != nil {
			err = errors.Join(err, o.Memory.Close())
		}
		return err
	}
	openDB := func(dir string) error {
		if !active {
			return nil
		}
		return o.DB.Reconnect(config.TeamDBPath(dir), func() error {
			if o.Memory == nil {
				return nil
			}
			return o.Memory.Reconnect(filepath.Join(dir, "episodic_memory.db"))
		})
	}
	if err := closeDB(); err != nil {
		return errors.Join(err, openDB(from))
	}
	if err := os.Rename(from, to); err != nil {
		return errors.Join(err, openDB(from))
	}
	if err = openDB(to); err == nil {
		err = config.SaveGlobalSettings(gs)
	}
	if err != nil {
		closeErr := closeDB()
		if undo := os.Rename(to, from); undo != nil {
			return errors.Join(err, closeErr, undo, openDB(to))
		}
		return errors.Join(err, closeErr, openDB(from))
	}
	if active {
		workspace := o.Paths.WorkspaceDir()
		o.Paths.SetTeamDir(to)
		o.Paths.SetWorkspaceDir(workspace)
	}
	return nil
}

func insideTeam(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && filepath.IsLocal(rel)
}
