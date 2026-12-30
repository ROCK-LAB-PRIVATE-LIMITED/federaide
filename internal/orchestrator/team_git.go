package orchestrator

import (
	"context"

	"github.com/rock-lab/fedlite/internal/i18n"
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
		// Both the TUI and bridge construct the engine before asking for
		// a password. Never hold a Git or orchestrator lock while waiting.
		if o.Keystore.WaitForUnlock(ctx) != nil {
			return
		}
		ok, _, conflict := teamgit.SyncWithConflict(ctx, o.Paths, o.Keystore, o.DB, "pull", teamDir, o.alertFn(), nil)
		if ok && ctx.Err() == nil {
			o.refreshTeamAfterPull(ctx)
		}
		o.notifyTeamConflict(ctx, conflict)
	})
}

func (o *Orchestrator) refreshTeamAfterPull(ctx context.Context) {
	o.Agents.LoadAgents()
	o.turnLock.Lock()
	if _, ok := o.Agents.GetAgent(o.activeAgent.Name); !ok {
		o.activeAgent = defaultAgent(o.Agents)
	}
	o.turnLock.Unlock()
	o.Sessions.SyncAllSessionsContext(ctx)
}

// Only published turns belong in the team snapshot. Private branches
// become visible together when their outermost parallel stage joins.
func (c *coordinator) syncPublishedTurn(message string) {
	c.turnLock.Lock()
	defer c.turnLock.Unlock()
	if c.batch != c.currentBatchID || c.ctx.Err() != nil {
		return
	}
	dir := c.Paths.TeamDir()
	c.runTeamGitLocked(func(ctx context.Context) {
		conflict := teamgit.AutoCommitState(ctx, c.Paths, c.Keystore, c.DB, dir, message, func(alert string) {
			logTo(c.hooks, "SECURITY", alert)
		})
		c.notifyTeamConflict(ctx, conflict)
	})
}

func (o *Orchestrator) notifyTeamConflict(ctx context.Context, c *teamgit.Conflict) {
	if c == nil || ctx.Err() != nil {
		return
	}
	if sink, ok := o.Hooks.(interface{ OnTeamGitConflict(teamgit.Conflict) }); ok {
		sink.OnTeamGitConflict(*c)
	}
}

// Run in a command worker. Team switching drains this operation before
// reconnecting the database or changing the active repository.
func (o *Orchestrator) TeamGitAction(dir, action string, expected *teamgit.Conflict) (bool, string, *teamgit.Conflict) {
	o.turnLock.Lock()
	ctx := o.teamGitContext
	if ctx == nil || ctx.Err() != nil || o.Paths.TeamDir() != dir {
		o.turnLock.Unlock()
		return false, i18n.T("team_git_stale", "Team Git state changed. Run /team sync again."), nil
	}
	o.teamGitWorkers.Add(1)
	o.turnLock.Unlock()
	defer o.teamGitWorkers.Done()
	ok, detail, c := teamgit.SyncWithConflict(ctx, o.Paths, o.Keystore, o.DB, action, dir, o.alertFn(), expected)
	if ok && action != "force-push" && ctx.Err() == nil {
		o.refreshTeamAfterPull(ctx)
	}
	return ok, detail, c
}
