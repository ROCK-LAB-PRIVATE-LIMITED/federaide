package session

import (
	"crypto/rand"
	"slices"

	"github.com/rock-lab/fedlite/internal/store"
)

// A branch shares immutable message payloads but owns its history slices,
// tool namespace and ordered journal. Only the scheduler joins branches.
type intercomBranch struct {
	parent   *SessionManager
	id, lead string
	events   []branchEvent
}
type branchEvent struct {
	sender       string
	ai, targeted bool
	msg          HistoryMessage
}

func (sm *SessionManager) Fork(lead string) *SessionManager {
	child := NewDetachedSession(sm.paths, sm.db, sm.agentMgr, nil)
	child.active.Store(sm.Scope().activation)
	child.branch = &intercomBranch{parent: sm.Scope(), lead: lead, id: "branch_" + rand.Text()}
	// The parent is frozen until the barrier. Copy only the lead's
	// history here, and bring in other participants lazily when they join.
	child.activeSessions[lead] = sm.GetHistory(lead)
	return child.Scope()
}

func (sm *SessionManager) inheritedHistory(name string) []HistoryMessage {
	for sm.branch != nil {
		sm = sm.branch.parent
		if history := sm.GetHistory(name); len(history) > 0 {
			return history
		}
	}
	return nil
}

func (sm *SessionManager) Root() *SessionManager {
	for sm.branch != nil {
		sm = sm.branch.parent
	}
	return sm
}

func (sm *SessionManager) IsBranch() bool { return sm.branch != nil }

func (sm *SessionManager) ToolSessionID() string {
	if sm.branch != nil {
		return sm.branch.id
	}
	return sm.CurrentSessionID()
}

func (sm *SessionManager) LookupToolResult(db *store.DB, id int64) (store.ToolResultRecord, bool, error) {
	for {
		rec, ok, err := db.GetToolResult(id, sm.ToolSessionID())
		if err != nil || ok || sm.branch == nil {
			return rec, ok, err
		}
		sm = sm.branch.parent
	}
}

func (sm *SessionManager) JoinBranch() error {
	b := sm.branch
	parent := b.parent
	if !parent.IsCurrent() {
		return nil
	}
	var moveErr error
	for _, e := range b.events {
		if len(e.msg.ToolOutputs) > 0 {
			moveErr = sm.db.MoveBranchResults(b.id, parent.ToolSessionID())
			break
		}
	}
	all := sm.agentMgr.AllAgents()
	active := parent.ActiveAgentNames()
	for _, name := range sm.ActiveAgentNames() {
		if !slices.Contains(active, name) {
			if a, ok := sm.agentMgr.GetAgent(name); ok {
				parent.JoinConversation(b.lead, a, all)
			}
		}
	}
	for _, e := range b.events {
		if e.targeted {
			parent.AppendTargetedUserMessage(e.sender, e.msg.Content)
			continue
		}
		parent.BroadcastMessage(e.sender, e.msg.Content, e.ai, e.msg.ToolOutputs, e.msg.ToolCalls, e.msg.AffectSnapshot)
	}
	return moveErr
}

// DiscardBranch releases unpublished tool records after a hard cancellation.
func (sm *SessionManager) DiscardBranch() {
	if sm.branch != nil && sm.db != nil {
		sm.db.DiscardBranchResults(sm.branch.id)
	}
}
