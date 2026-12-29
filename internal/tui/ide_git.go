package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
)

type ideGitTab int

const (
	gitChanges ideGitTab = iota
	gitHistory
	gitBranches
	gitRemote
	gitTabCount
)

type ideGit struct {
	ctx            context.Context
	cancel         context.CancelFunc
	folder         string
	repo           gitrepo.Repository
	snapshot       gitrepo.Snapshot
	tab            ideGitTab
	cursor         [gitTabCount]int
	page           int
	allChanges     bool
	staged         bool
	resolving      bool
	conflicts      []gitrepo.File
	conflictCursor int
	marks          map[gitrepo.File]bool
	detail         *ideGitDetail
	form           *ideGitForm
	confirm        *ideGitConfirmation
	busy           bool
	message        string
	alert          string
}

type ideGitDetail struct {
	commit       gitrepo.Commit
	files        []gitrepo.File
	file         int // Zero selects the complete diff.
	filesLimited bool
	picking      bool
	pickerCursor int
	staged       bool
	lines        []string
	truncated    bool
	row, column  int
}

type ideGitForm struct {
	checking      bool
	warnedURL     string
	invalidPSK    bool
	savedRelayURL string
	relayURL      string
	psk           []byte
	problem       string
	action        string
	fields        []textinput.Model
	cursor        int
	hasPAT        bool
	clearPAT      bool
	token         []byte
}

type ideGitConfirmation struct {
	text string
	run  func() tea.Cmd
}

type ideGitResult struct {
	screen   *ideGit
	repo     *gitrepo.Repository
	snapshot *gitrepo.Snapshot
	page     int
	detail   *ideGitDetail
	settings *gitrepo.RemoteSettings
	err      error
	success  string
	alert    string
}

func (s *ideScreen) gitFolder(workspace string) string {
	if b := s.browser; b != nil && b.dir != nil {
		if b.cursor >= 0 && b.cursor < len(b.dir.entries) {
			entry := b.dir.entries[b.cursor]
			if !entry.parent {
				if entry.directory && filepath.Base(entry.path) != ".git" {
					return entry.path
				}
				return filepath.Dir(entry.path)
			}
		}
		return b.dir.path
	}
	if s.disk.path != "" {
		return filepath.Dir(s.disk.path)
	}
	return workspace
}

func (m *Model) openIDEGit() tea.Cmd {
	s := m.ide
	if s.pending {
		return nil
	}
	paths := m.orch.Paths
	folder := s.gitFolder(paths.WorkspaceDir())
	if gitrepo.ManagedWorkspaceContains(paths, folder) && paths.LoadTeamSettings().WorkspaceRemote == "" {
		return m.showToast(toastWarn, uiText("workspace_git_disabled"))
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.git = &ideGit{ctx: ctx, cancel: cancel, folder: folder, allChanges: true}
	return s.git.refresh(0)
}

func (s *ideScreen) closeGit() {
	if s.git != nil {
		s.git.cancel()
		if s.git.form != nil {
			clear(s.git.form.token)
		}
		s.git = nil
	}
}

func (g *ideGit) command(work func(context.Context) ideGitResult) tea.Cmd {
	g.busy, g.message = true, ""
	return func() tea.Msg {
		result := work(g.ctx)
		result.screen = g
		return result
	}
}

func (g *ideGit) refresh(page int) tea.Cmd {
	folder := g.folder
	lowMem := iphoneMode.Load()
	return g.command(func(ctx context.Context) ideGitResult {
		repo, err := gitrepo.Open(ctx, folder, lowMem)
		if err != nil || repo.Root == "" {
			return ideGitResult{repo: &repo, err: err}
		}
		snap, err := repo.Snapshot(ctx, page)
		return ideGitResult{repo: &repo, snapshot: &snap, page: page, err: err}
	})
}

func (g *ideGit) mutate(work func(context.Context) error) tea.Cmd {
	repo, page := g.repo, g.page
	return g.command(func(ctx context.Context) ideGitResult {
		err := work(ctx)
		snap, readErr := repo.Snapshot(ctx, page)
		if err == nil {
			err = readErr
		}
		return ideGitResult{snapshot: &snap, page: page, err: err, success: uiText("ide_git_done")}
	})
}

func (m *Model) finishIDEGit(msg ideGitResult) tea.Cmd {
	if m.ide == nil || m.ide.git != msg.screen {
		// A remote alarm must still reach the user if they left the Git view.
		if msg.alert != "" {
			return m.showToast(toastError, msg.alert)
		}
		return nil
	}
	g := msg.screen
	g.busy = false
	if msg.repo != nil {
		g.repo = *msg.repo
	}
	if msg.snapshot != nil {
		hadConflicts := len(g.conflicts) > 0
		g.snapshot, g.page = *msg.snapshot, msg.page
		g.conflicts = nil
		for _, file := range g.snapshot.Files {
			if file.Status == 'U' {
				g.conflicts = append(g.conflicts, file)
			}
		}
		if len(g.conflicts) == 0 && g.resolving {
			g.resolving, g.tab = false, gitChanges
			if msg.err == nil {
				msg.success = uiText("ide_git_conflicts_resolved")
				if g.snapshot.MergeInProgress {
					msg.success = uiText("ide_git_merge_commit_ready")
				}
			}
		} else if !hadConflicts && len(g.conflicts) > 0 {
			g.resolving, g.tab, g.detail = true, gitChanges, nil
		}
		g.conflictCursor = min(g.conflictCursor, max(0, len(g.conflicts)-1))
		g.marks = nil
		for i, count := range []int{len(g.changeFiles()), len(g.snapshot.Commits), len(g.snapshot.Branches), 4} {
			g.cursor[i] = min(g.cursor[i], max(0, count-1))
		}
		if m.orch.Paths.WorkspaceDir() == g.repo.Root {
			m.gitBranch = g.snapshot.Branch
		}
	}
	if msg.detail != nil {
		g.detail = msg.detail
	}
	if msg.alert != "" {
		g.alert = msg.alert
	}
	if msg.err != nil {
		g.message = cleanMCPText(msg.err.Error())
		return nil
	}
	g.message = msg.success
	if msg.settings != nil {
		settings := *msg.settings
		g.form = newGitCredentialForm("remote", settings.URL, settings.Username)
		if !g.snapshot.ManagedRemote {
			for i := range g.form.fields[:2] {
				g.form.fields[i].EchoMode = textinput.EchoNormal
			}
		}
		g.form.hasPAT = settings.HasPAT
		return g.form.fields[0].Focus()
	}
	return nil
}

func (g *ideGit) changeFiles() []gitrepo.File {
	if g.allChanges {
		return g.snapshot.Files
	}
	var files []gitrepo.File
	for _, f := range g.snapshot.Files {
		if f.Staged == g.staged {
			files = append(files, f)
		}
	}
	return files
}

func (g *ideGit) selectedFile() (gitrepo.File, bool) {
	index := g.cursor[gitChanges]
	files := g.changeFiles()
	if index >= 0 && index < len(files) {
		return files[index], true
	}
	return gitrepo.File{}, false
}

func (g *ideGit) selectedChanges(files []gitrepo.File, current gitrepo.File, selected bool) []gitrepo.File {
	var marked []gitrepo.File
	for _, f := range files {
		if g.marks[f] {
			marked = append(marked, f)
		}
	}
	if len(marked) == 0 && selected {
		return []gitrepo.File{current}
	}
	return marked
}

func (g *ideGit) openDiff(detail ideGitDetail, loadFiles bool) tea.Cmd {
	repo := g.repo
	detail.row, detail.column, detail.lines, detail.truncated = 0, 0, nil, false
	detail.picking = false
	return g.command(func(ctx context.Context) ideGitResult {
		if loadFiles {
			files, truncated, err := repo.CommitFiles(ctx, detail.commit.ID)
			if err != nil {
				return ideGitResult{err: err}
			}
			detail.files, detail.filesLimited = files, truncated
		}
		var file *gitrepo.File
		if detail.file > 0 && detail.file <= len(detail.files) {
			file = &detail.files[detail.file-1]
		}
		var diff gitrepo.Diff
		var err error
		if detail.commit.ID == "" && !detail.staged && file == nil {
			diff, err = repo.WorktreeDiff(ctx, detail.files)
		} else {
			diff, err = repo.Diff(ctx, detail.commit.ID, detail.staged, file)
		}
		if diff.Text != "" {
			detail.lines = strings.Split(strings.TrimSuffix(diff.Text, "\n"), "\n")
		}
		detail.truncated = diff.Truncated
		return ideGitResult{detail: &detail, err: err}
	})
}

func (g *ideGit) textForm(action string, labels, values []string) tea.Cmd {
	g.form, g.message = newIDEGitForm(action, labels, values), ""
	return g.form.fields[0].Focus()
}

func newIDEGitForm(action string, labels, values []string) *ideGitForm {
	form := &ideGitForm{action: action}
	for i, label := range labels {
		field := textinput.New()
		field.Prompt = label + "  "
		field.CharLimit = editorLimit(config.EditorInput)
		field.SetValue(values[i])
		field.CursorEnd()
		form.fields = append(form.fields, field)
	}
	return form
}

func (m *Model) handleIDEGitForm(key tea.KeyMsg) tea.Cmd {
	g := m.ide.git
	form := g.form
	if form.action == "remote" {
		return handleGitCredentialKey(form, key, func() { g.form = nil }, func(url, user string, pat []byte) tea.Cmd {
			repo, ks := g.repo, m.orch.Keystore
			return g.mutate(func(ctx context.Context) error {
				return repo.SaveRemote(ctx, ks, url, user, pat, form.clearPAT)
			})
		}, func() { g.message = uiText("ide_git_input_required") })
	}
	switch key.String() {
	case "esc":
		g.form = nil
		return nil
	case "tab", "shift+tab", "enter":
		if key.Type != tea.KeyEnter || form.cursor < len(form.fields)-1 {
			step := 1
			if key.Type == tea.KeyShiftTab {
				step = -1
			}
			form.fields[form.cursor].Blur()
			form.cursor = (form.cursor + step + len(form.fields)) % len(form.fields)
			return form.fields[form.cursor].Focus()
		}
	}
	if key.Type != tea.KeyCtrlS && key.Type != tea.KeyEnter {
		var cmd tea.Cmd
		form.fields[form.cursor], cmd = form.fields[form.cursor].Update(key)
		return cmd
	}
	value := strings.TrimSpace(form.fields[0].Value())
	if value == "" {
		g.message = uiText("ide_git_input_required")
		return nil
	}
	repo := g.repo
	switch form.action {
	case "commit":
		g.form = nil
		return g.mutate(func(ctx context.Context) error {
			return repo.WithWorkspaceRules(m.orch.Paths).Commit(ctx, m.orch.Keystore, value, false)
		})
	case "amend":
		g.form = nil
		return g.ask(uiText("ide_git_confirm_amend"), func() tea.Cmd {
			return g.mutate(func(ctx context.Context) error {
				return repo.WithWorkspaceRules(m.orch.Paths).Commit(ctx, m.orch.Keystore, value, true)
			})
		})
	case "branch":
		g.form = nil
		return g.mutate(func(ctx context.Context) error { return repo.Do(ctx, "branch", "--", value) })
	case "tag":
		id := g.detail.commit.ID
		g.form = nil
		return g.mutate(func(ctx context.Context) error { return repo.Do(ctx, "tag", "--", value, id) })
	}
	return nil
}

func (g *ideGit) ask(text string, run func() tea.Cmd) tea.Cmd {
	g.confirm = &ideGitConfirmation{text, run}
	g.message = ""
	return nil
}

func (m *Model) handleIDEGitKey(key tea.KeyMsg) tea.Cmd {
	s, g := m.ide, m.ide.git
	if key.Type == tea.KeyCtrlG && !key.Alt {
		s.closeGit()
		return m.checkIDEChanges(nil)
	}
	if g.busy {
		if key.Type == tea.KeyEsc {
			s.closeGit()
			return m.checkIDEChanges(nil)
		}
		return nil
	}
	if g.confirm != nil {
		switch key.String() {
		case "y", "Y":
			run := g.confirm.run
			g.confirm = nil
			return run()
		case "n", "N", "esc":
			g.confirm = nil
		}
		return nil
	}
	if g.form != nil {
		return m.handleIDEGitForm(key)
	}
	if g.detail != nil {
		return g.handleDetailKey(key, m.ideViewHeight())
	}
	if key.Type == tea.KeyEsc && !g.resolving {
		s.closeGit()
		return m.checkIDEChanges(nil)
	}
	if key.String() == "r" {
		return g.refresh(g.page)
	}
	if g.repo.Root == "" {
		if key.String() == "i" && gitrepo.ManagedWorkspaceContains(m.orch.Paths, g.folder) {
			return m.showToast(toastWarn, uiText("workspace_git_disabled"))
		}
		if key.String() == "i" && g.message == "" {
			return g.ask(fmt.Sprintf(uiText("ide_git_confirm_init"), gitOneLine(g.folder)), func() tea.Cmd {
				folder := g.folder
				lowMem := iphoneMode.Load()
				return g.command(func(ctx context.Context) ideGitResult {
					if err := gitrepo.Init(ctx, folder); err != nil {
						return ideGitResult{err: err}
					}
					repo, err := gitrepo.Open(ctx, folder, lowMem)
					if err != nil {
						return ideGitResult{err: err}
					}
					snapshot, err := repo.Snapshot(ctx, 0)
					return ideGitResult{repo: &repo, snapshot: &snapshot, err: err}
				})
			})
		}
		return nil
	}
	switch key.String() {
	case "tab", "right":
		g.tab, g.resolving = (g.tab+1)%gitTabCount, false
		return nil
	case "shift+tab", "left":
		g.tab, g.resolving = (g.tab+gitTabCount-1)%gitTabCount, false
		return nil
	case "1", "2", "3", "4":
		g.tab, g.resolving = ideGitTab(key.String()[0]-'1'), false
		return nil
	}
	if g.resolving {
		return m.handleGitConflictKey(key)
	}
	repo := g.repo
	rows := max(1, m.ideViewHeight()-7)
	switch g.tab {
	case gitChanges:
		if key.String() == "v" {
			switch {
			case g.allChanges:
				g.allChanges, g.staged = false, true
			case g.staged:
				g.staged = false
			default:
				g.allChanges = true
			}
			g.cursor[gitChanges] = 0
			return nil
		}
		files := g.changeFiles()
		if gitMoveList(key, &g.cursor[g.tab], len(files), rows) {
			return nil
		}
		file, selected := g.selectedFile()
		switch key.String() {
		case " ":
			if selected {
				if g.marks == nil {
					g.marks = make(map[gitrepo.File]bool)
				}
				g.marks[file] = !g.marks[file]
			}
		case "enter":
			if selected {
				if file.Status == 'U' {
					return m.openGitConflict(file)
				}
				diffFiles := gitDiffFiles(files, file.Staged)
				return g.openDiff(ideGitDetail{files: diffFiles, file: slices.Index(diffFiles, file) + 1, staged: file.Staged}, false)
			}
		case "d":
			staged := g.staged || g.allChanges && selected && file.Staged
			return g.openDiff(ideGitDetail{files: gitDiffFiles(files, staged), staged: staged}, false)
		case "S", "U":
			stage := key.String() == "S" && !g.staged
			if len(g.conflicts) > 0 {
				g.resolving = true
				return nil
			}
			head := g.snapshot.Head
			return g.mutate(func(ctx context.Context) error { return repo.SetAllStaged(ctx, stage, head) })
		case "s", "u":
			unstage := key.String() == "u" || g.staged
			selected := g.selectedChanges(files, file, selected)
			selected = slices.DeleteFunc(selected, func(f gitrepo.File) bool { return f.Status == 'U' || f.Staged != unstage })
			if len(selected) != 0 {
				head := g.snapshot.Head
				return g.mutate(func(ctx context.Context) error {
					if unstage {
						return repo.Unstage(ctx, head, selected)
					}
					return repo.Stage(ctx, selected)
				})
			}
		case "x":
			if !g.staged {
				selected := slices.DeleteFunc(g.selectedChanges(files, file, selected), func(f gitrepo.File) bool { return f.Status == 'U' || f.Staged })
				if len(selected) == 0 {
					return nil
				}
				prompt := fmt.Sprintf(uiText("ide_git_confirm_discard_multiple"), len(selected))
				if len(selected) == 1 {
					prompt = fmt.Sprintf(uiText("ide_git_confirm_discard"), gitOneLine(selected[0].Path))
				}
				return g.ask(prompt, func() tea.Cmd {
					return g.mutate(func(ctx context.Context) error { return repo.Discard(ctx, selected) })
				})
			}
		case "c":
			return g.textForm("commit", []string{uiText("ide_git_commit_message")}, []string{""})
		case "a":
			if g.snapshot.Head != "" {
				return g.textForm("amend", []string{uiText("ide_git_commit_message")}, []string{g.snapshot.LastSubject})
			}
		case "i":
			return m.openIDE(filepath.Join(repo.Root, ".gitignore"))
		case "m":
			g.resolving = len(g.conflicts) > 0
		}
	case gitHistory:
		commits := g.snapshot.Commits
		if gitMoveList(key, &g.cursor[g.tab], len(commits), rows) {
			return nil
		}
		switch key.String() {
		case "enter":
			if len(commits) != 0 {
				return g.openDiff(ideGitDetail{commit: commits[g.cursor[g.tab]]}, true)
			}
		case "n":
			if g.snapshot.MoreHistory {
				g.cursor[g.tab] = 0
				return g.refresh(g.page + 1)
			}
		case "p":
			if g.page > 0 {
				g.cursor[g.tab] = 0
				return g.refresh(g.page - 1)
			}
		}
	case gitBranches:
		return g.handleBranchKey(key, rows)
	case gitRemote:
		return m.handleGitRemoteKey(key, rows)
	}
	return nil
}

func gitDiffFiles(files []gitrepo.File, staged bool) []gitrepo.File {
	var out []gitrepo.File
	for _, file := range files {
		if file.Staged == staged && file.Status != 'U' {
			out = append(out, file)
		}
	}
	return out
}

func gitMoveList(key tea.KeyMsg, cursor *int, count, rows int) bool {
	switch key.String() {
	case "up", "k":
		*cursor--
	case "down", "j":
		*cursor++
	case "pgup":
		*cursor -= rows
	case "pgdown":
		*cursor += rows
	case "home":
		*cursor = 0
	case "end":
		*cursor = count - 1
	default:
		return false
	}
	*cursor = max(0, min(*cursor, count-1))
	return true
}

func (g *ideGit) handleBranchKey(key tea.KeyMsg, rows int) tea.Cmd {
	repo, branches := g.repo, g.snapshot.Branches
	if gitMoveList(key, &g.cursor[g.tab], len(branches), rows) {
		return nil
	}
	switch key.String() {
	case "n":
		return g.textForm("branch", []string{uiText("ide_git_branch_name")}, []string{""})
	case "a":
		if g.snapshot.MergeInProgress {
			return g.ask(uiText("ide_git_confirm_abort_merge"), func() tea.Cmd {
				return g.mutate(func(ctx context.Context) error { return repo.Do(ctx, "merge", "--abort") })
			})
		}
	}
	if len(branches) == 0 || branches[g.cursor[g.tab]].Current {
		return nil
	}
	name := branches[g.cursor[g.tab]].Name
	switch key.String() {
	case "enter":
		return g.mutate(func(ctx context.Context) error { return repo.Do(ctx, "checkout", name, "--") })
	case "m":
		return g.ask(fmt.Sprintf(uiText("ide_git_confirm_merge"), gitOneLine(name)), func() tea.Cmd {
			return g.mutate(func(ctx context.Context) error { return repo.Do(ctx, "merge", "--no-edit", "--", name) })
		})
	case "x":
		return g.ask(fmt.Sprintf(uiText("ide_git_confirm_delete_branch"), gitOneLine(name)), func() tea.Cmd {
			return g.mutate(func(ctx context.Context) error { return repo.Do(ctx, "branch", "-d", "--", name) })
		})
	}
	return nil
}

func (m *Model) handleGitRemoteKey(key tea.KeyMsg, rows int) tea.Cmd {
	g, ks := m.ide.git, m.orch.Keystore
	repo, page := g.repo, g.page
	if gitMoveList(key, &g.cursor[g.tab], 4, rows) {
		return nil
	}
	action := key.String()
	if key.Type == tea.KeyEnter {
		action = [...]string{"e", "f", "l", "p"}[g.cursor[g.tab]]
	}
	if action == "e" {
		if gitrepo.ManagedWorkspaceContains(m.orch.Paths, repo.Root) {
			return m.showToast(toastWarn, uiText("workspace_git_disabled"))
		}
		return g.command(func(ctx context.Context) ideGitResult {
			settings, err := repo.RemoteSettings(ctx, ks)
			return ideGitResult{settings: &settings, err: err}
		})
	}
	operation, ok := map[string]string{"f": "fetch", "l": "pull", "p": "push"}[action]
	if !ok {
		return nil
	}
	target, branch := g.snapshot.Remote, g.snapshot.Branch
	run := func() tea.Cmd {
		return g.command(func(ctx context.Context) ideGitResult {
			var alert string
			err := repo.Sync(ctx, ks, operation, target, branch, func() { alert = gitauth.CompromisedMessage() })
			snapshot, nextErr := repo.Snapshot(ctx, page)
			if err == nil {
				err = nextErr
			}
			return ideGitResult{snapshot: &snapshot, page: page, err: err, alert: alert, success: uiText("ide_git_done")}
		})
	}
	if operation == "push" && g.snapshot.Remote != "" {
		display := gitOneLine(target)
		if g.snapshot.ManagedRemote {
			display = "origin"
		}
		return g.ask(fmt.Sprintf(uiText("ide_git_confirm_push"), gitOneLine(g.snapshot.Branch), display), run)
	}
	return run()
}

func (g *ideGit) handleDetailKey(key tea.KeyMsg, height int) tea.Cmd {
	d := g.detail
	rows := max(1, height-8)
	if d.picking {
		if gitMoveList(key, &d.pickerCursor, len(d.files)+1, rows) {
			return nil
		}
		switch key.String() {
		case "esc", "f":
			d.picking = false
		case "enter":
			next := *d
			next.file = d.pickerCursor
			return g.openDiff(next, false)
		}
		return nil
	}
	switch key.String() {
	case "esc":
		g.detail = nil
	case "f":
		d.pickerCursor, d.picking = d.file, true
	case "0", "[", "]":
		next := *d
		switch key.String() {
		case "0":
			next.file = 0
		case "[":
			next.file = max(0, d.file-1)
		case "]":
			next.file = min(len(d.files), d.file+1)
		}
		if next.file != d.file {
			return g.openDiff(next, false)
		}
	case "t":
		if d.commit.ID != "" {
			return g.textForm("tag", []string{uiText("ide_git_tag_name")}, []string{""})
		}
	case "left":
		d.column = max(0, d.column-8)
	case "right":
		d.column += 8
	default:
		gitMoveList(key, &d.row, max(1, len(d.lines)-rows+1), rows)
	}
	return nil
}
