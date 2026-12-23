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
	if !iphoneMode.Load() {
		return iphonePrimaryView{}
	}
	view := iphonePrimaryView{overlay: m.overlay}
	switch m.overlay {
	case overlayNone:
		if m.backgroundNavigationAllowed() {
			view.chat = m.activeBackgroundChat()
		}
	case overlayBackground:
	case overlayTeams:
		if m.teamPicker.adding {
			view.step = 1
		} else if m.teamPicker.deleting {
			view.step = 2
		}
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
