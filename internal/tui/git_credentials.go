package tui

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

func newGitCredentialForm(kind, url, user string) *ideGitForm {
	form := newIDEGitForm(kind, []string{uiText("https_git_remote_url"), uiText("ide_git_username"), uiText("ide_git_pat")}, []string{url, user, ""})
	// A fixed capacity avoids reallocating and leaving prior token copies behind.
	form.token = make([]byte, 0, 4096)
	return form
}

func handleGitCredentialKey(form *ideGitForm, key tea.KeyMsg, closeForm func(), save func(string, string, []byte) tea.Cmd, missingURL func()) tea.Cmd {
	switch key.Type {
	case tea.KeyEsc:
		clear(form.token)
		closeForm()
		return nil
	case tea.KeyCtrlD:
		clear(form.token)
		form.token = form.token[:0]
		form.clearPAT = !form.clearPAT
		return nil
	case tea.KeyTab, tea.KeyShiftTab, tea.KeyEnter, tea.KeyCtrlS:
		if key.Type == tea.KeyCtrlS || key.Type == tea.KeyEnter && form.cursor == 2 {
			url := strings.TrimSpace(form.fields[0].Value())
			if url == "" {
				missingURL()
				return nil
			}
			user, token := form.fields[1].Value(), form.token
			form.token = nil
			closeForm()
			return save(url, user, token)
		}
		form.fields[form.cursor].Blur()
		step := 1
		if key.Type == tea.KeyShiftTab {
			step = 2
		}
		form.cursor = (form.cursor + step) % 3
		if form.cursor == 2 {
			return nil
		}
		return form.fields[form.cursor].Focus()
	}
	if form.cursor != 2 {
		var cmd tea.Cmd
		form.fields[form.cursor], cmd = form.fields[form.cursor].Update(key)
		return cmd
	}
	switch key.Type {
	case tea.KeyBackspace, tea.KeyDelete:
		if len(form.token) != 0 {
			_, n := utf8.DecodeLastRune(form.token)
			index := len(form.token) - n
			clear(form.token[index:])
			form.token = form.token[:index]
		}
	case tea.KeyCtrlU:
		clear(form.token)
		form.token = form.token[:0]
	case tea.KeyRunes:
		defer clear(key.Runes)
		for _, r := range key.Runes {
			n := utf8.RuneLen(r)
			if n > 0 && !unicode.IsControl(r) && len(form.token)+n <= cap(form.token) {
				form.token = utf8.AppendRune(form.token, r)
			}
		}
		form.clearPAT = false
	}
	return nil
}

func isGitCredentialCommand(input string) bool {
	parts := strings.Fields(input)
	return len(parts) >= 2 && (strings.EqualFold(parts[0], "/team") || strings.EqualFold(parts[0], "/teams")) &&
		(strings.EqualFold(parts[1], "git") || strings.EqualFold(parts[1], "relay") || strings.EqualFold(parts[1], "workspace") && len(parts) == 2)
}

type gitCredentialDefaults struct {
	form      *ideGitForm
	url, user string
}

func (m *Model) openTeamGitCredentials(kind string, args []string) tea.Cmd {
	if len(args) > 1 {
		return m.showToast(toastError, uiText("git_pat_use_form"))
	}
	url, user := "", ""
	if len(args) > 0 {
		url = args[0]
	}
	form := newGitCredentialForm(kind, url, user)
	m.gitCredentials = form
	m.overlay = overlayGitCredentials
	focus := form.fields[0].Focus()
	if len(args) != 0 {
		return focus
	}
	paths, ks := m.orch.Paths, m.orch.Keystore
	dir := paths.TeamDir()
	return tea.Batch(focus, func() tea.Msg {
		var url, user string
		if kind == "git" {
			url, user = teamgit.TeamGitRemote(paths, ks, dir)
		} else if kind == "workspace" {
			settings := gitrepo.WorkspaceRemoteSettings(context.Background(), paths, ks, dir)
			url, user = settings.URL, settings.Username
		} else {
			url, user = mesh.RelayRemote(paths, ks, dir)
		}
		return gitCredentialDefaults{form, url, user}
	})
}

func (m *Model) handleTeamGitCredentialKey(key tea.KeyMsg) tea.Cmd {
	form := m.gitCredentials
	return handleGitCredentialKey(form, key, func() {
		m.gitCredentials = nil
		m.overlay = overlayNone
	}, func(url, user string, pat []byte) tea.Cmd {
		paths, ks := m.orch.Paths, m.orch.Keystore
		dir, hooks := paths.TeamDir(), m.hooks
		return func() tea.Msg {
			defer clear(pat)
			if form.action == "git" {
				if err := teamgit.SaveTeamGitRemote(paths, ks, url, user, pat, dir); err != nil {
					return cmdOutputMsg{title: uiText("git"), text: uiText("save_failed") + err.Error()}
				}
				return cmdOutputMsg{title: uiText("git"), text: uiText("saved_team_git_remote_pat")}
			}
			if form.action == "workspace" {
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				defer cancel()
				if err := gitrepo.SaveWorkspaceRemote(ctx, paths, ks, dir, url, user, pat); err != nil {
					return cmdOutputMsg{title: uiText("workspace_git_title"), text: err.Error()}
				}
				return cmdOutputMsg{title: uiText("workspace_git_title"), text: uiText("workspace_git_saved")}
			}
			if err := mesh.SaveRelayRemote(paths, ks, url, user, pat, dir); err != nil {
				return cmdOutputMsg{title: uiText("mesh"), text: uiText("save_failed") + err.Error()}
			}
			if mesh.AutoPublishManifest(paths, ks, dir, func(alert string) {
				if hooks != nil {
					hooks.OnLog("SECURITY", alert)
				}
			}) {
				return cmdOutputMsg{title: uiText("mesh"), text: uiText("relay_configured_and_team_manifest_published")}
			}
			return cmdOutputMsg{title: uiText("mesh"), text: uiText("relay_credentials_saved_but_sync_publish_failed")}
		}
	}, func() { m.appendLog(uiText("git"), uiText("ide_git_input_required")) })
}
