package tui

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

func newGitCredentialForm(kind, url, user string) *ideGitForm {
	form := newIDEGitForm(kind, []string{uiText("https_git_remote_url"), uiText("ide_git_username"), uiText("ide_git_pat")}, []string{url, user, ""})
	for i := range form.fields[:2] {
		form.fields[i].EchoMode = textinput.EchoPassword
		form.fields[i].EchoCharacter = '•'
	}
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
	form.token = editCredential(form.token, key)
	if key.Type == tea.KeyRunes {
		form.clearPAT = false
	}
	return nil
}

func editCredential(token []byte, key tea.KeyMsg) []byte {
	switch key.Type {
	case tea.KeyBackspace, tea.KeyDelete:
		if len(token) != 0 {
			_, n := utf8.DecodeLastRune(token)
			index := len(token) - n
			clear(token[index:])
			token = token[:index]
		}
	case tea.KeyCtrlU:
		clear(token)
		token = token[:0]
	case tea.KeySpace:
		if len(token) < cap(token) {
			token = append(token, ' ')
		}
	case tea.KeyRunes:
		defer clear(key.Runes)
		for _, r := range key.Runes {
			n := utf8.RuneLen(r)
			if n > 0 && !unicode.IsControl(r) && len(token)+n <= cap(token) {
				token = utf8.AppendRune(token, r)
			}
		}

	}
	return token
}

func inlinePSK(input string) bool {
	parts := strings.Fields(input)
	return len(parts) > 2 && (strings.EqualFold(parts[0], "/team") || strings.EqualFold(parts[0], "/teams")) && strings.EqualFold(parts[1], "psk")
}

func isGitCredentialCommand(input string) bool {
	parts := strings.Fields(input)
	return len(parts) >= 2 && strings.EqualFold(parts[0], "/team") &&
		(strings.EqualFold(parts[1], "git") || strings.EqualFold(parts[1], "psk") || strings.EqualFold(parts[1], "relay") || strings.EqualFold(parts[1], "workspace") && len(parts) == 2)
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
	if kind == "relay" {
		form.psk = make([]byte, 0, 4096)
		form.fields[0].Prompt = ""
		form.fields[1].Prompt = ""
	}
	m.gitCredentials = form
	m.overlay = overlayGitCredentials
	focus := form.fields[0].Focus()
	if len(args) != 0 && kind != "relay" {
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
	if form.checking && key.Type != tea.KeyEsc {
		return nil
	}
	if form.action == "git" && form.cursor == 0 && (key.Type == tea.KeyTab || key.Type == tea.KeyEnter) {
		if raw := strings.TrimSpace(form.fields[0].Value()); raw != "" {
			return checkAccess(form, raw)
		}
	}
	if form.action == "git" {
		form.problem = ""
	}
	if form.psk != nil {
		return m.relaySetupKey(form, key)
	}
	return handleGitCredentialKey(form, key, func() {
		m.gitCredentials = nil
		m.overlay = overlayNone
	}, func(url, user string, pat []byte) tea.Cmd {
		paths, ks := m.orch.Paths, m.orch.Keystore
		dir := paths.TeamDir()
		return func() tea.Msg {
			defer clear(pat)
			if form.action == "git" {
				if err := teamgit.SaveTeamGitRemote(paths, ks, url, user, pat, dir); err != nil {
					return cmdOutputMsg{title: uiText("git"), text: uiText("save_failed") + err.Error()}
				}
				return cmdOutputMsg{title: uiText("git"), text: uiText("saved_team_git_remote_pat")}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			if err := gitrepo.SaveWorkspaceRemote(ctx, paths, ks, dir, url, user, pat); err != nil {
				return cmdOutputMsg{title: uiText("workspace_git_title"), text: err.Error()}
			}
			return cmdOutputMsg{title: uiText("workspace_git_title"), text: uiText("workspace_git_saved")}
		}
	}, func() { m.appendLog(uiText("git"), uiText("ide_git_input_required")) })
}

func (m *Model) relaySetupKey(f *ideGitForm, key tea.KeyMsg) tea.Cmd {
	if f.cursor == 3 && key.Type != tea.KeyEsc {
		// Never silently discard part of a key or submit a rejected paste as
		// a blank key (which would keep or generate a different relay key).
		if key.Type == tea.KeyCtrlU {
			f.invalidPSK = false
		}
		if key.Type == tea.KeyRunes {
			size := len(f.psk)
			for _, r := range key.Runes {
				size += utf8.RuneLen(r)
				if !utf8.ValidRune(r) || unicode.IsControl(r) || size > cap(f.psk) {
					f.invalidPSK = true
					break
				}
			}
		}
		if key.Type == tea.KeySpace && len(f.psk) == cap(f.psk) {
			f.invalidPSK = true
		}
		if f.invalidPSK {
			clear(key.Runes)
			clear(f.psk)
			f.psk = f.psk[:0]
			f.problem = uiText("psk_invalid")
			return nil
		}
	}
	f.problem = ""
	switch key.Type {
	case tea.KeyEsc:
		clear(f.token)
		clear(f.psk)
		m.gitCredentials = nil
		m.overlay = overlayNone
		return nil
	case tea.KeyCtrlB, tea.KeyShiftTab:
		if f.cursor == 0 || f.action == "psk" && f.cursor == 3 {
			return nil
		}
		if f.cursor < 2 {
			f.fields[f.cursor].Blur()
		}
		f.cursor--
	case tea.KeyEnter, tea.KeyTab:
		if f.cursor == 0 {
			url, err := gitauth.ValidateRemoteURL(f.fields[0].Value())
			if err != nil {
				f.problem = err.Error()
				return nil
			}
			if f.relayURL != "" && url != f.relayURL {
				clear(f.token)
				f.token = f.token[:0]
				clear(f.psk)
				f.psk = f.psk[:0]
			}
			f.relayURL = url
			f.fields[0].SetValue(url)
			if f.warnedURL != url {
				return checkAccess(f, url)
			}
			if key.Type != tea.KeyEnter {
				f.problem = uiText("relay_proceed")
				return nil
			}
			f.warnedURL = ""
		}
		if f.cursor == 2 && len(bytes.TrimSpace(f.token)) == 0 && f.relayURL != f.savedRelayURL {
			f.problem = uiText("relay_pat_required")
			return nil
		}
		if f.action == "psk" && len(bytes.TrimSpace(f.psk)) == 0 {
			f.problem = uiText("psk_required")
			return nil
		}
		if f.cursor == 4 {
			if key.Type != tea.KeyEnter {
				return nil
			}
			if f.action == "psk" {
				paths, ks, secret := m.orch.Paths.Snapshot(), m.orch.Keystore, f.psk
				f.psk = nil
				m.gitCredentials = nil
				m.overlay = overlayNone
				return func() tea.Msg {
					defer clear(secret)
					if mesh.SetTeamPSK(paths, ks, secret) != nil {
						return cmdOutputMsg{title: uiText("mesh"), text: uiText("credential_save_error")}
					}
					return cmdOutputMsg{title: uiText("mesh"), text: uiText("updated_channel_psk")}
				}
			}
			return m.saveRelaySetup(f)
		}
		if f.cursor < 2 {
			f.fields[f.cursor].Blur()
		}
		f.cursor++
	default:
		if f.cursor < 2 {
			var cmd tea.Cmd
			f.warnedURL = ""
			f.fields[f.cursor], cmd = f.fields[f.cursor].Update(key)
			return cmd
		}
		if f.cursor == 2 {
			if key.Type == tea.KeyCtrlD {
				clear(f.token)
				f.token = f.token[:0]
				f.clearPAT = true
				return nil
			}
			f.token = editCredential(f.token, key)
			if key.Type == tea.KeyRunes {
				f.clearPAT = false
			}
		} else if f.cursor == 3 {
			f.psk = editCredential(f.psk, key)
		}
		return nil
	}
	if f.cursor < 2 {
		return f.fields[f.cursor].Focus()
	}
	return nil
}

func (m *Model) renderRelaySetup(w, h int) string {
	f := m.gitCredentials
	titles := []string{"https_relay_repo_url", "ide_git_username", "ide_git_pat", "relay_psk", "relay_review"}
	hints := []string{"relay_url_hint", "relay_user_hint", "relay_pat_hint", "relay_psk_hint", "relay_review_hint"}
	subtitle, footer := uiText(hints[f.cursor]), uiText("setup_nav")
	if f.action == "psk" {
		subtitle = uiText("psk_required")
		if f.problem != "" {
			subtitle = f.problem
		}
		rows := []string{strings.Repeat("•", min(len(f.psk), max(1, w-12)))}
		if f.cursor == 4 {
			rows = []string{oneLine(m.orch.Paths.TeamName())}
			subtitle = uiText("psk_review")
			footer = uiText("psk_confirm")
		}
		return m.renderOverlayModal(fmt.Sprintf("%d/2  %s", f.cursor-2, uiText("psk_replace")), subtitle, rows, -1, footer, w, h)
	}
	var rows []string
	switch f.cursor {
	case 0, 1:
		rows = []string{m.modalInputView(&f.fields[f.cursor], w)}
	case 2, 3:
		secret := f.token
		if f.cursor == 3 {
			secret = f.psk
		}
		rows = []string{strings.Repeat("•", min(len(secret), max(1, w-12)))}
	case 4:
		footer = uiText("relay_confirm")
		pat, psk := uiText("relay_pat_keep"), uiText("relay_psk_keep")
		if len(bytes.TrimSpace(f.token)) > 0 {
			pat = uiText("relay_pat_new")
		}
		if len(bytes.TrimSpace(f.psk)) > 0 {
			psk = uiText("relay_psk_new")
		}
		rows = []string{oneLine(m.orch.Paths.TeamName()), uiText("https_relay_repo_url") + " · " + credentialStatus(f.fields[0].Value() != ""), uiText("ide_git_username") + " · " + credentialStatus(f.fields[1].Value() != ""), pat, psk}
	}
	if f.problem != "" {
		subtitle = oneLine(f.problem)
	}
	return m.renderOverlayModal(fmt.Sprintf("%d/5  %s", f.cursor+1, uiText(titles[f.cursor])), subtitle, rows, -1, footer, w, h)
}

func (m *Model) saveRelaySetup(f *ideGitForm) tea.Cmd {
	paths, ks, hooks := m.orch.Paths.Snapshot(), m.orch.Keystore, m.hooks
	url, user := f.fields[0].Value(), strings.TrimSpace(f.fields[1].Value())
	pat, psk := f.token, f.psk
	f.token, f.psk = nil, nil
	m.gitCredentials = nil
	m.overlay = overlayNone
	return func() tea.Msg {
		if err := mesh.ConfigureRelay(paths, ks, url, user, pat, psk); err != nil {
			return cmdOutputMsg{title: uiText("mesh"), text: uiText("credential_save_error")}
		}
		ok := mesh.AutoPublishManifest(paths, ks, paths.TeamDir(), func(alert string) {
			if hooks != nil {
				hooks.OnLog("SECURITY", alert)
			}
		})
		if ok {
			return cmdOutputMsg{title: uiText("mesh"), text: uiText("relay_configured_and_team_manifest_published")}
		}
		return cmdOutputMsg{title: uiText("mesh"), text: uiText("relay_credentials_saved_but_sync_publish_failed")}
	}
}

// Only the URL is captured by the worker. An old result cannot advance a
// closed or replaced form, and the user can cancel while offline.
type accessResult struct {
	form *ideGitForm
	url  string
	err  error
}

func checkAccess(f *ideGitForm, url string) tea.Cmd {
	f.checking = true
	f.problem = uiText("repo_checking")
	relay := f.action == "relay"
	return func() tea.Msg {
		return accessResult{f, url, gitauth.CheckRepositoryAccess(context.Background(), url, relay)}
	}
}

func (m *Model) finishAccess(msg accessResult) tea.Cmd {
	f := msg.form
	if !f.checking {
		return nil
	}
	f.checking = false
	f.problem = ""
	if strings.TrimSpace(f.fields[0].Value()) != msg.url {
		return nil
	}
	if msg.err != nil {
		f.problem = msg.err.Error()
	}
	p := &m.teamPicker
	if m.overlay == overlayTeams && p.adding && p.step == setupTeamURL && p.remotes[0] == f {
		p.problem = f.problem
		if msg.err != nil {
			return nil
		}
		f.fields[0].Blur()
		p.step++
		return p.focus()
	}
	if m.overlay != overlayGitCredentials || m.gitCredentials != f || f.cursor != 0 {
		return nil
	}
	if msg.err != nil {
		if f.action == "relay" && (msg.err == gitauth.PublicRelay || msg.err == gitauth.UnknownRelay) {
			f.warnedURL = msg.url
			f.problem += " " + uiText("relay_proceed")
		}
		return nil
	}
	f.fields[0].Blur()
	f.cursor++
	return f.fields[1].Focus()
}
