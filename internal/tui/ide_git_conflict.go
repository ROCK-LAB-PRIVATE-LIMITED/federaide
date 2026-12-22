package tui

import (
	"context"
	"path/filepath"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/gitrepo"
)

func (m *Model) openGitConflict(file gitrepo.File) tea.Cmd {
	owner := m.ide
	path := filepath.Join(owner.git.repo.Root, filepath.FromSlash(file.Path))
	for _, editor := range m.ideScreens {
		if editor != owner && editor.disk.path == path && editor.buffer != nil {
			editor.gitOwner, editor.editorVisible = owner, true
			return m.activateIDE(editor)
		}
	}
	return m.openIDEFileScreen(path, false, owner)
}

func (m *Model) gitConflictOwner() *ideScreen {
	owner := m.ide.gitOwner
	if owner != nil && owner.git != nil && slices.Contains(m.ideScreens, owner) {
		return owner
	}
	return nil
}

func (m *Model) returnToGitConflicts(owner *ideScreen) tea.Cmd {
	return tea.Batch(m.activateIDE(owner), owner.git.refresh(owner.git.page))
}

func (m *Model) handleGitConflictKey(key tea.KeyMsg) tea.Cmd {
	g := m.ide.git
	if gitMoveList(key, &g.conflictCursor, len(g.conflicts), max(1, m.ideViewHeight()-8)) {
		return nil
	}
	switch key.String() {
	case "esc":
		g.resolving, g.message = false, ""
	case "enter", "s":
		if g.conflictCursor >= len(g.conflicts) {
			return nil
		}
		file := g.conflicts[g.conflictCursor]
		if key.Type == tea.KeyEnter {
			return m.openGitConflict(file)
		}
		path := filepath.Join(g.repo.Root, filepath.FromSlash(file.Path))
		for _, editor := range m.ideScreens {
			if editor.disk.path == path && (editor.pending || editor.buffer != nil && editor.buffer.dirty || editor.tableDraft != nil) {
				g.message = uiText("ide_git_conflict_save_first")
				return nil
			}
		}
		repo := g.repo
		return g.mutate(func(ctx context.Context) error { return repo.StageResolution(ctx, file.Path) })
	}
	return nil
}
