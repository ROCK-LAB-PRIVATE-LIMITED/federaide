package config

import (
	"crypto/rand"
	"fmt"
	"maps"
	"path/filepath"
	"sync/atomic"
)

// TeamBinding is local to this installation. Never resolve credentials from
// team_settings.json, which can arrive via Git.
type TeamBinding struct {
	Scope       string `json:"scope"`
	PolicyScope string `json:"policy_scope"`
}

var teamBindings atomic.Pointer[map[string]TeamBinding]

func cacheTeamBindings(gs GlobalSettings) {
	bindings := maps.Clone(gs.TeamBindings)
	teamBindings.Store(&bindings)
}

func teamBinding(dir string) TeamBinding {
	if b := teamBindings.Load(); b != nil {
		return (*b)[dir]
	}
	return TeamBinding{}
}

// TeamStorageDir returns a key namespace, never a path for file I/O.
func TeamStorageDir(dir string) string {
	if scope := teamBinding(dir).Scope; scope != "" {
		return scope
	}
	return dir
}

func policyScope(dir string) string {
	if scope := teamBinding(dir).PolicyScope; scope != "" {
		return scope
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// BindMovedTeam records the original namespaces before the directory moves.
// Reusing the vacated path must never grant access to the moved team's keys.
func (gs *GlobalSettings) BindMovedTeam(from, to string) {
	binding := TeamBinding{Scope: TeamStorageDir(from), PolicyScope: policyScope(from)}
	if gs.TeamBindings == nil {
		gs.TeamBindings = make(map[string]TeamBinding)
	}
	var id [16]byte
	rand.Read(id[:])
	fresh := filepath.Join(SysDir(), "team_scopes", fmt.Sprintf("team_%x", id))
	gs.TeamBindings[from] = TeamBinding{Scope: fresh, PolicyScope: fresh}
	gs.TeamBindings[to] = binding
}
