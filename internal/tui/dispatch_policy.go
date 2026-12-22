package tui

import (
	"errors"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/activeskill"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/react"
)

type dispatchPolicyPanel struct {
	paths             *config.Paths
	peers             []string
	peer, fingerprint string
	tools             []string
	allowed           []string
	state             config.BackgroundStatePermissions
	cursor            int
	input             textinput.Model
	password          string
	busy              bool
	err               string
}

type dispatchPolicyResult struct {
	panel       *dispatchPolicyPanel
	action      string
	peers       []string
	fingerprint string
	policy      config.IncomingDispatchPolicy
	err         error
}

func (m *Model) openDispatchPolicy() tea.Cmd {
	p := &dispatchPolicyPanel{paths: m.orch.Paths.Snapshot(), input: textinput.New(), busy: true}
	m.dispatchPolicy, m.overlay = p, overlayDispatchPolicy
	return func() tea.Msg {
		return dispatchPolicyResult{panel: p, action: "peers", peers: mesh.PeerTeamNames(p.paths, "")}
	}
}

func (m *Model) loadDispatchPolicy(p *dispatchPolicyPanel, password string, unlock bool) tea.Cmd {
	p.busy = true
	keys, paths, peer := m.orch.Keystore, p.paths, p.peer
	return func() tea.Msg {
		result := dispatchPolicyResult{panel: p, action: "load"}
		fingerprint, err := mesh.ScheduledDispatchFingerprint(paths, peer)
		if err == nil && unlock {
			err = keys.Unlock(password)
		}
		if err == nil {
			result.policy, err = keys.IncomingDispatchPolicy(paths.TeamDir(), fingerprint)
		}
		result.err = err
		if err == nil {
			result.fingerprint = fingerprint
		}
		return result
	}
}

func (m *Model) dispatchToolNames(team string, saved []string) []string {
	names := append(slices.Clone(saved), react.AdditionalDispatchToolNames()...)
	for _, tool := range m.manageableTools() {
		if strings.HasPrefix(tool.id, contractor.Prefix) {
			profile, ok := config.Contractor(tool.id)
			if !ok || profile.Folder == "" {
				continue
			}
		}
		if tool.id != "" && tool.id != "background_terminal_job" && tool.id != "resume_background_terminal" {
			names = append(names, tool.id)
		}
		for _, child := range tool.group {
			names = append(names, child.id)
		}
	}
	for _, agent := range m.orch.Agents.AllAgents() {
		library := activeskill.Library{Team: team, Agent: agent.Name}
		for _, skill := range library.List() {
			names = append(names, skill.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (p *dispatchPolicyPanel) promptPassword(action string) tea.Cmd {
	p.password, p.err = action, ""
	p.input.Reset()
	p.input.EchoMode = textinput.EchoPassword
	p.input.EchoCharacter = '•'
	p.input.CharLimit = 8192
	return p.input.Focus()
}

func (m *Model) finishDispatchPolicy(result dispatchPolicyResult) tea.Cmd {
	p := m.dispatchPolicy
	if p == nil || p != result.panel {
		return nil
	}
	p.busy = false
	if result.err != nil {
		switch {
		case errors.Is(result.err, config.ErrInvalidContractorDispatch):
			p.err = uiText("contractor_dispatch_folder_invalid")
			return p.input.Focus()
		case errors.Is(result.err, config.ErrKeystoreLocked):
			return p.promptPassword("unlock")
		case errors.Is(result.err, config.ErrInvalidMasterPassword):
			p.err = uiText("schedule_password_wrong")
			return p.input.Focus()
		default:
			p.err = cleanMCPText(result.err.Error())
			if p.password == "" {
				p.peer = ""
			}
			return nil
		}
	}
	p.password, p.err, p.cursor = "", "", 0
	switch result.action {
	case "peers":
		p.peers = result.peers
	case "load":
		p.fingerprint, p.allowed, p.state = result.fingerprint, result.policy.Tools, result.policy.State
		p.tools = m.dispatchToolNames(p.paths.TeamDir(), p.allowed)
	case "save":
		p.peer, p.fingerprint = "", ""
		return m.showToast(toastSuccess, uiText("dispatch_policy_saved"))
	}
	return nil
}

func (m *Model) dispatchPolicyKey(key tea.KeyMsg) tea.Cmd {
	p := m.dispatchPolicy
	if p == nil || p.busy {
		return nil
	}
	if !key.Paste && key.String() == "esc" {
		switch {
		case p.password != "":
			if p.password == "unlock" {
				p.peer = ""
			}
			p.password, p.err = "", ""
			p.input.Reset()
		case p.peer != "":
			p.peer, p.err, p.cursor = "", "", 0
		default:
			m.dispatchPolicy, m.overlay = nil, overlayNone
		}
		return nil
	}
	if p.password != "" {
		if !key.Paste && key.String() == "enter" {
			password := p.input.Value()
			if password == "" {
				p.err = uiText("schedule_password_empty")
				return nil
			}
			p.input.Reset()
			p.err = ""
			if p.password == "unlock" {
				return m.loadDispatchPolicy(p, password, true)
			}
			p.busy = true
			keys, paths, peer, expected := m.orch.Keystore, p.paths, p.peer, p.fingerprint
			policy := config.IncomingDispatchPolicy{Tools: slices.Clone(p.allowed), State: p.state}
			return func() tea.Msg {
				fingerprint, err := mesh.ScheduledDispatchFingerprint(paths, peer)
				if err == nil && fingerprint != expected {
					err = errors.New(uiText("dispatch_policy_peer_changed"))
				}
				if err == nil {
					err = keys.SaveIncomingDispatchPolicy(paths.TeamDir(), expected, password, policy)
				}
				return dispatchPolicyResult{panel: p, action: "save", err: err}
			}
		}
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(key)
		return cmd
	}
	if key.Paste {
		return nil
	}
	count := len(p.peers)
	if p.peer != "" {
		count = len(p.tools) + 2
	}
	if count == 0 {
		return nil
	}
	switch key.String() {
	case "up", "k":
		p.cursor = max(0, p.cursor-1)
	case "down", "j":
		p.cursor = min(count-1, p.cursor+1)
	case "enter", " ":
		if p.peer == "" {
			p.peer, p.err, p.cursor = p.peers[p.cursor], "", 0
			return m.loadDispatchPolicy(p, "", false)
		}
		switch p.cursor {
		case 0:
			p.state.Memory = !p.state.Memory
			return nil
		case 1:
			p.state.Affect = !p.state.Affect
			return nil
		}
		selected := p.tools[p.cursor-2]
		if i := slices.Index(p.allowed, selected); i >= 0 {
			p.allowed = slices.Delete(p.allowed, i, i+1)
		} else {
			p.allowed = append(p.allowed, selected)
		}
	case "ctrl+s":
		if p.peer != "" {
			return p.promptPassword("save")
		}
	}
	return nil
}

func (m *Model) renderDispatchPolicy(w, h int) string {
	p := m.dispatchPolicy
	if p.password != "" {
		title, controls := "dispatch_policy_save", "schedule_password_save_keys"
		if p.password == "unlock" {
			title, controls = "dispatch_policy_unlock", "schedule_password_unlock_keys"
		}
		return m.renderKeyringPassword(&p.input, title, controls, p.err, p.busy, w, h)
	}
	rows, subtitle, controls := p.peers, uiText("dispatch_policy_default"), uiText("dispatch_policy_peers_keys")
	if p.busy {
		subtitle = uiText("dispatch_policy_loading")
	} else if p.peer != "" {
		subtitle, controls = cleanMCPText(p.peer), uiText("dispatch_policy_tools_keys")
		rows = make([]string, 0, len(p.tools)+2)
		check := func(set bool, name string) string {
			if set {
				return "[x] " + name
			}
			return "[ ] " + name
		}
		rows = append(rows, check(p.state.Memory, uiText("background_memory_permission")), check(p.state.Affect, uiText("background_affect_permission")))
		for _, name := range p.tools {
			rows = append(rows, check(slices.Contains(p.allowed, name), cleanMCPText(name)))
		}
	}
	if p.err != "" {
		subtitle = p.err
	}
	return m.renderOverlayModal(uiText("dispatch_policy_title"), subtitle, rows, p.cursor, controls, w, h)
}
