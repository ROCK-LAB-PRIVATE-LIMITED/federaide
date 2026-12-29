package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite/internal/gitrepo"
)

func gitOneLine(text string) string {
	return oneLine(cleanMCPText(text))
}

func gitFileLabel(file gitrepo.File) string {
	return fmt.Sprintf("%c  %s", file.Status, gitFileName(file))
}

func gitFileName(file gitrepo.File) string {
	name := gitOneLine(file.Path)
	if file.OldPath != "" {
		name = gitOneLine(file.OldPath) + " → " + name
	}
	return name
}

func gitVisibleList(count, cursor, rows int, line func(int) string) []string {
	start := max(0, cursor-rows+1)
	out := make([]string, 0, min(rows, count))
	for i := start; i < min(start+rows, count); i++ {
		out = append(out, line(i))
	}
	return out
}

type gitTabLabel struct {
	text          string
	row, col, end int
}

func gitTabLabels(width int) [gitTabCount]gitTabLabel {
	names := [...]string{uiText("ide_git_changes"), uiText("ide_git_history"), uiText("ide_git_branches"), uiText("ide_git_remote")}
	var labels [gitTabCount]gitTabLabel
	row, col := 1, 0
	for i, name := range names {
		text := TruncateANSI(strconv.Itoa(i+1)+" "+name, width, "…")
		columns := ansi.StringWidth(text)
		if col > 0 && col+columns > width {
			row++
			col = 0
		}
		labels[i] = gitTabLabel{text, row, col, col + columns}
		col += columns + 2
	}
	return labels
}

func (m *Model) selectGitTabAt(g *ideGit, x, y int) {
	if g.repo.Root == "" || g.busy || g.form != nil || g.confirm != nil {
		return
	}
	for i, label := range gitTabLabels(max(1, m.width)) {
		if y == label.row && x >= label.col && x < label.end {
			g.tab, g.detail, g.resolving = ideGitTab(i), nil, false
			return
		}
	}
}

func (m *Model) renderIDEGit(g *ideGit, width, height int) string {
	width, height = max(1, width), max(1, height)
	location := g.folder
	if g.repo.Root != "" {
		location = g.repo.Root
	}
	title := m.sty.HeaderTitle.Render(TruncateANSI(uiText("git")+"  "+gitOneLine(location), width, "…"))
	lines := []string{title}
	footer := uiText("ide_git_navigation")
	if g.repo.Root != "" {
		for i, label := range gitTabLabels(width) {
			if label.row == len(lines) {
				lines = append(lines, "")
			}
			style := m.sty.HeaderMeta
			if i == int(g.tab) {
				style = m.sty.PopupSelected.Padding(0)
			}
			if label.col > 0 {
				lines[label.row] += "  "
			}
			lines[label.row] += style.Render(label.text)
		}
		branch := gitOneLine(g.snapshot.Branch)
		if branch == "" {
			branch = uiText("ide_git_detached")
		}
		if g.snapshot.MergeInProgress {
			branch += "  ·  " + uiText("ide_git_merge_in_progress")
		}
		lines = append(lines, TruncateANSI(m.sty.DialogHint.Render(branch), width, "…"))
	}
	rows := max(0, height-len(lines)-2)
	var body []string
	switch {
	case g.confirm != nil:
		body = []string{g.confirm.text}
		footer = uiText("ide_git_confirm_keys")
	case g.form != nil:
		body, footer = m.renderGitForm(g.form, width)
	case g.busy:
		body = []string{uiText("ide_git_working")}
		footer = uiText("ide_git_close_keys")
	case g.repo.Root == "":
		if g.message == "" {
			body = []string{uiText("ide_git_no_repo")}
			footer = uiText("ide_git_init_keys")
		} else {
			footer = uiText("ide_git_close_keys")
		}
	case g.detail != nil:
		body, footer = m.renderGitDetail(g.detail, width, rows)
	case g.resolving:
		body = []string{m.sty.DialogTitle.Render(fmt.Sprintf(uiText("ide_git_conflict_count"), len(g.conflicts)))}
		body = append(body, gitVisibleList(len(g.conflicts), g.conflictCursor, max(0, rows-1), func(i int) string {
			return m.renderGitChange(g.conflicts[i], i == g.conflictCursor, false, width)
		})...)
		footer = uiText("ide_git_conflict_keys")
	default:
		body, footer = m.renderGitTab(g, width, rows)
	}
	for i := 0; i < rows; i++ {
		if i < len(body) {
			lines = append(lines, TruncateANSI(body[i], width, "…"))
		} else {
			lines = append(lines, "")
		}
	}
	status := g.message
	if g.alert != "" {
		status = g.alert
	}
	if height > len(lines) {
		lines = append(lines, m.sty.DialogHint.Render(TruncateANSI(gitOneLine(status), width, "…")))
	}
	if height > len(lines) {
		lines = append(lines, m.sty.DialogHint.Render(m.rollLine("ide.git.keys", footer, width, false)))
	}
	return strings.Join(lines[:min(height, len(lines))], "\n")
}

func (m *Model) gitListLine(selected bool, text string) string {
	if selected {
		return m.sty.PopupSelected.Render("› " + text)
	}
	return "  " + text
}

func (m *Model) renderGitChange(file gitrepo.File, selected, marked bool, width int) string {
	p := m.sty.Palette
	status, row := uiText("ide_git_changed"), m.sty.gitChanged
	switch file.Status {
	case '?':
		status, row = uiText("ide_git_untracked"), lipgloss.NewStyle().Foreground(lipgloss.Color(p.FgBase))
	case 'U':
		status, row = uiText("ide_git_conflicted"), lipgloss.NewStyle().Foreground(lipgloss.Color(p.Error))
	case 'A':
		status = uiText("ide_git_added")
	case 'D':
		status = uiText("ide_git_deleted")
	}
	cursor := "  "
	if selected {
		cursor = "› "
	}
	mark := "□ "
	if marked {
		mark = "■ "
	}
	state := uiText("ide_git_unstaged")
	if file.Staged {
		state = uiText("ide_git_staged")
	}
	prefix := cursor + mark
	if file.Status != 'U' {
		prefix += " " + state + " "
	}
	prefix += " " + status + "  "
	name := gitFileName(file)
	if selected {
		name = m.rollLine("ide.git.selected-change", name, width-ansi.StringWidth(prefix), false)
	}
	return row.Render(prefix + name)
}

func (m *Model) renderGitTab(g *ideGit, width, rows int) ([]string, string) {
	snap := g.snapshot
	cursor := g.cursor[g.tab]
	switch g.tab {
	case gitChanges:
		files := g.changeFiles()
		stagedCount := 0
		for _, file := range snap.Files {
			if file.Staged {
				stagedCount++
			}
		}
		workingCount := len(snap.Files) - stagedCount - len(g.conflicts)
		caption := uiText("ide_git_unstaged")
		footer := uiText("ide_git_worktree_keys")
		if g.allChanges {
			caption = uiText("ide_git_all_changes")
			footer = uiText("ide_git_all_changes_keys")
		} else if g.staged {
			caption = uiText("ide_git_staged")
			footer = uiText("ide_git_index_keys")
		}
		body := []string{m.sty.ToolName.Render(fmt.Sprintf(uiText("ide_git_status_counts"), caption, workingCount, stagedCount))}
		if len(g.conflicts) > 0 {
			body = append(body, m.sty.DialogWarn.Render(uiText("ide_git_open_conflicts")))
		}
		if snap.FilesTruncated {
			body = append(body, uiText("ide_git_file_list_truncated"))
		}
		if len(files) == 0 {
			body = append(body, uiText("ide_git_no_changes"))
		}
		body = append(body, gitVisibleList(len(files), cursor, max(0, rows-len(body)), func(i int) string {
			return m.renderGitChange(files[i], i == cursor, g.marks[files[i]], width)
		})...)
		return body, footer
	case gitHistory:
		body := []string{m.sty.ToolName.Render(fmt.Sprintf(uiText("ide_git_history_page"), g.page+1))}
		if len(snap.Commits) == 0 {
			body = append(body, uiText("ide_git_no_commits"))
		}
		body = append(body, gitVisibleList(len(snap.Commits), cursor, max(0, rows-len(body)), func(i int) string {
			c := snap.Commits[i]
			return m.gitListLine(i == cursor, gitOneLine(strings.TrimSpace(c.ShortID+"  "+c.Date+"  "+c.Tags+"  "+c.Subject)))
		})...)
		return body, uiText("ide_git_history_keys")
	case gitBranches:
		body := gitVisibleList(len(snap.Branches), cursor, rows, func(i int) string {
			b := snap.Branches[i]
			name := gitOneLine(b.Name)
			if b.Current {
				name += "  " + uiText("ide_git_current")
			}
			return m.gitListLine(i == cursor, name)
		})
		if len(body) == 0 {
			body = []string{uiText("ide_git_no_branches")}
		}
		return body, uiText("ide_git_branch_keys")
	case gitRemote:
		remote, counts := snap.Remote, uiText("ide_git_remote_unfetched")
		if remote == "" {
			remote = uiText("ide_git_remote_unset")
		} else if snap.ManagedRemote {
			remote = "origin · " + credentialStatus(true)
		}
		if snap.HasRemoteCounts {
			counts = fmt.Sprintf(uiText("ide_git_remote_counts"), snap.Ahead, snap.Behind)
		}
		body := []string{gitOneLine(remote), counts}
		labels := []string{uiText("ide_git_configure"), uiText("ide_git_fetch"), uiText("ide_git_pull"), uiText("ide_git_push")}
		body = append(body, gitVisibleList(len(labels), cursor, max(0, rows-len(body)), func(i int) string {
			return m.gitListLine(i == cursor, labels[i])
		})...)
		return body, uiText("ide_git_remote_keys")
	}
	return nil, ""
}

func (m *Model) renderGitForm(form *ideGitForm, width int) ([]string, string) {
	body, footer := []string{}, uiText("ide_git_form_keys")
	if form.token != nil {
		body = append(body, m.sty.ToolName.Render(uiText("ide_git_configure")))
		footer = uiText("ide_git_credentials_keys")
	}
	for i := range form.fields {
		field := &form.fields[i]
		if form.token != nil && i == 2 {
			label := field.Prompt
			if form.cursor == i {
				label = m.sty.ToolName.Render(label)
			}
			body = append(body, label+strings.Repeat("•", min(len(form.token), max(1, width-ansi.StringWidth(label)))))
			continue
		}
		field.Width = max(1, width-ansi.StringWidth(field.Prompt)-1)
		body = append(body, field.View())
	}
	if form.action == "remote" && form.clearPAT {
		body = append(body, uiText("ide_git_pat_clear"))
	} else if form.action == "remote" && form.hasPAT {
		body = append(body, uiText("ide_git_pat_keep"))
	}
	return body, footer
}

func (m *Model) renderGitDetail(d *ideGitDetail, width, rows int) ([]string, string) {
	body := make([]string, 0, rows)
	if d.commit.ID != "" {
		c := d.commit
		body = append(body, m.sty.ToolName.Render(gitOneLine(strings.TrimSpace(c.ShortID+"  "+c.Subject+"  "+c.Tags))),
			m.sty.DialogHint.Render(gitOneLine(c.Date+"  "+c.Author)))
	}
	label := uiText("ide_git_all_files")
	if d.file > 0 {
		label = gitFileLabel(d.files[d.file-1])
	}
	if d.picking {
		if d.filesLimited {
			body = append(body, uiText("ide_git_file_list_truncated"))
		}
		body = append(body, gitVisibleList(len(d.files)+1, d.pickerCursor, max(0, rows-len(body)), func(i int) string {
			name := uiText("ide_git_all_files")
			if i > 0 {
				file := d.files[i-1]
				name = gitFileLabel(file)
				if i == d.pickerCursor {
					prefix := fmt.Sprintf("%c  ", file.Status)
					available := width - m.sty.PopupSelected.GetHorizontalFrameSize() - ansi.StringWidth("› "+prefix)
					name = prefix + m.rollLine("ide.git.selected-diff-file", gitFileName(file), available, false)
				}
			}
			return m.gitListLine(i == d.pickerCursor, name)
		})...)
		return body, uiText("ide_git_picker_keys")
	}
	body = append(body, fmt.Sprintf(uiText("ide_git_diff_scope"), label, len(d.files)))
	if d.truncated {
		body = append(body, uiText("ide_git_diff_truncated"))
	}
	if len(d.lines) == 0 {
		body = append(body, uiText("ide_git_empty_diff"))
	}
	for i := min(d.row, max(0, len(d.lines)-1)); i < len(d.lines) && len(body) < rows; i++ {
		line := d.lines[i]
		text := ansi.Cut(cleanMCPText(strings.ReplaceAll(line, "\t", "    ")), d.column, d.column+width)
		switch {
		case strings.HasPrefix(line, "diff "), strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
			text = m.sty.ToolName.Render(text)
		case strings.HasPrefix(line, "@@"):
			text = m.sty.DialogHint.Render(text)
		case strings.HasPrefix(line, "+"):
			text = lipgloss.NewStyle().Foreground(lipgloss.Color(m.sty.Palette.DiffInsertFg)).Render(text)
		case strings.HasPrefix(line, "-"):
			text = lipgloss.NewStyle().Foreground(lipgloss.Color(m.sty.Palette.DiffDeleteFg)).Render(text)
		}
		body = append(body, text)
	}
	footer := uiText("ide_git_diff_keys")
	if d.commit.ID != "" {
		footer = uiText("ide_git_commit_diff_keys")
	}
	return body, footer
}
