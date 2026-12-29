package tui

import tea "github.com/charmbracelet/bubbletea"

// iSH shares the primary buffer between chat, background views and the
// shortcut dialogs. Only changes of view or step require clearing the screen.
type iphonePrimaryView struct {
	chat    *backgroundChat
	overlay overlayKind
	step    int
}

func (m *Model) iphonePrimaryView() iphonePrimaryView {
	if !m.usesPrimaryChat() {
		return iphonePrimaryView{}
	}
	view := iphonePrimaryView{overlay: m.overlay}
	switch m.overlay {
	case overlayNone:
		if m.backgroundNavigationAllowed() {
			view.chat = m.activeBackgroundChat()
		}
	case overlayBackground:
	case overlayDispatchPolicy:
		if p := m.dispatchPolicy; p != nil {
			if p.password != "" {
				view.step = 2
			} else if p.peer != "" {
				view.step = 1
			}
		}
	case overlayTeamConflict:
		if m.teamConflict != nil && m.teamConflict.confirm {
			view.step = 1
		}
	case overlayTeams:
		if m.teamPicker.adding {
			view.step = m.teamPicker.step + 1
		} else if m.teamPicker.deleting {
			view.step = 4
		}
	case overlayGitCredentials:
		if m.gitCredentials == nil || m.gitCredentials.psk == nil {
			return iphonePrimaryView{}
		}
		view.step = m.gitCredentials.cursor
	case overlayRunSetup:
		if m.ideRunSetup != nil {
			view.step = m.ideRunSetup.step
		}
	case overlayIDE:
		// Folder pickers use the IDE tree. The full editor retains its own screen.
		if m.ide == nil || m.ide.pathAction == "" {
			return iphonePrimaryView{}
		}
	default:
		return iphonePrimaryView{}
	}
	return view
}

func (v iphonePrimaryView) visible() bool {
	return v.overlay != overlayNone || v.chat != nil
}

func (m *Model) iphonePrimaryClearCmd(previous iphonePrimaryView) tea.Cmd {
	next := m.iphonePrimaryView()
	if m.inAltScreen || m.altScreenPending || m.altScreenExiting || m.primaryClearPending ||
		previous == next || (!previous.visible() && !next.visible()) {
		return nil
	}
	m.primaryClearPending = true
	return tea.Sequence(clearNativeScrollback, tea.ClearScreen, func() tea.Msg { return primaryScreenClearedMsg{} })
}
