package orchestrator

import (
	"context"

	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/internal/worker"
)

// The team Git context and worker registration share turnLock. Team changes
// and shutdown hold chatLock while draining workers before touching the DB.
func (o *Orchestrator) startTeamGit() {
	o.turnLock.Lock()
	o.teamGitContext, o.cancelTeamGit = context.WithCancel(context.Background())
	o.turnLock.Unlock()
}

func (o *Orchestrator) stopTeamGit() {
	o.turnLock.Lock()
	if o.cancelTeamGit != nil {
		o.cancelTeamGit()
	}
	o.turnLock.Unlock()
	o.teamGitWorkers.Wait()
}

func (o *Orchestrator) runTeamGitLocked(run func(context.Context)) {
	ctx := o.teamGitContext
	if ctx == nil || ctx.Err() != nil {
		return
	}
	o.teamGitWorkers.Add(1)
	go func() {
		defer o.teamGitWorkers.Done()
		defer worker.Recover(nil)
		run(ctx)
	}()
}

func (o *Orchestrator) initTeamGit() {
	teamDir := o.Paths.TeamDir()
	if !teamgit.InitTeamGitRepo(teamDir, o.Keystore, o.DB) {
		return
	}
	o.turnLock.Lock()
	defer o.turnLock.Unlock()
	o.runTeamGitLocked(func(ctx context.Context) {
		_, _ = teamgit.SyncTeamRemoteContext(ctx, o.Paths, o.Keystore, o.DB, "pull", teamDir, o.alertFn())
	})
}
