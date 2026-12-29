package tui

import (
	"bytes"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/rock-lab/fedlite/internal/mesh"
	"github.com/rock-lab/fedlite/internal/session"
	"github.com/rock-lab/fedlite/internal/teamgit"
	"github.com/rock-lab/fedlite/tests/_fixtures"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRegressionTeamCommands(t *testing.T) {
	m := regModel(t)
	for _, arg := range []string{"switch", "delete", "workspace bad"} {
		m.handleTeamCmd(strings.Fields(arg))
		if m.toastType != toastWarn || m.toastText == "" {
			t.Fatal(arg, m.toastText)
		}
	}
	for _, name := range []string{"One", "Two"} {
		m.handleTeamCmd([]string{"create", name})
		if m.orch.Paths.TeamName() != name {
			t.Fatal(name, m.orch.Paths.TeamName(), m.toastText)
		}
	}
	two := m.orch.Paths.TeamDir()
	for _, args := range [][]string{{"create", "One"}, {"create", "oNe", "other"}, {"create", "Unique", "o_ne"}, {"switch", filepath.Join(t.TempDir(), "one")}} {
		m.handleTeamCmd(args)
		if m.toastType != toastError || m.orch.Paths.TeamDir() != two {
			t.Fatalf("accepted colliding team %v: %s", args, m.toastText)
		}
	}
	m.handleTeamCmd(nil)
	if !strings.Contains(m.items[len(m.items)-1].(*SystemLogItem).Text, "Two") {
		t.Error("team list missing")
	}
	m.handleTeamCmd([]string{"switch", "oNE"})
	if m.orch.Paths.TeamName() != "One" {
		t.Fatal(m.toastText)
	}
	paths := m.orch.Paths
	before := gitrepo.WorkspaceAllowlist(paths.LoadTeamSettings())
	for _, rule := range []string{"docs", "reset"} {
		m.handleTeamCmd([]string{"workspace", "whitelist", rule})
		actual := gitrepo.WorkspaceAllowlist(paths.LoadTeamSettings())
		if rule == "docs" && !slices.Contains(actual, rule) || rule == "reset" && !slices.Equal(before, actual) {
			t.Error(rule, actual, m.toastText)
		}
	}
	m.handleTeamCmd([]string{"workspace", "whitelist"})
	m.handleTeamCmd([]string{"workspace", "off"})
	for _, action := range []string{"pull", "push", "sync"} {
		msg := m.handleTeamCmd([]string{"workspace", action})().(cmdOutputMsg)
		if msg.text == "" || msg.text == uiText("ide_git_done") {
			t.Error(action, msg)
		}
		msg = m.handleTeamCmd([]string{action})().(cmdOutputMsg)
		if !strings.Contains(msg.text, uiText("failed_suffix")) {
			t.Error(action, msg)
		}
	}
	m.handleTeamCmd([]string{"readme"})
	if err := os.WriteFile(filepath.Join(two, "README.md"), []byte("second team fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	m.handleTeamCmd([]string{"switch", two})
	m.handleTeamCmd([]string{"readme"})
	if !strings.Contains(m.items[len(m.items)-1].(*SystemLogItem).Text, "second team fixture") {
		t.Error("wrong readme", m.toastText)
	}
	m.handleTeamCmd([]string{"delete", "Missing"})
	if m.toastType != toastError {
		t.Fatal("missing team accepted")
	}
	m.handleTeamCmd([]string{"delete", "Two"})
	if m.orch.Paths.TeamDir() == two {
		t.Fatal("deleted team still active")
	}
	for _, entry := range config.LoadGlobalSettings().RegisteredTeams {
		if entry.Name == "Two" {
			t.Fatal("registration still present")
		}
	}
	if _, err := os.Stat(filepath.Join(two, "README.md")); err != nil {
		t.Fatal("unregister removed data", err)
	}
}

func TestRenameActiveLegacyTeam(t *testing.T) {
	m := regModel(t)
	m.handleTeamCmd([]string{"create", "Studio_legacy"})
	paths := m.orch.Paths
	dir := paths.TeamDir()
	m.handleTeamCmd([]string{"rename", "Studio", "West"})
	if paths.TeamName() != "Studio West" || paths.TeamDir() != dir {
		t.Fatal(paths.TeamName(), m.toastText)
	}
	m.handleTeamCmd([]string{"rename", "Default"})
	if paths.TeamName() != "Studio West" {
		t.Fatal("accepted duplicate name")
	}
	for _, team := range config.LoadGlobalSettings().RegisteredTeams {
		if team.Path == dir && team.Name == "Studio West" {
			return
		}
	}
	t.Fatal("team registration did not follow the rename")
}

func TestTeamSetupSteps(t *testing.T) {
	m := regModel(t)
	for _, item := range buildSlashCommandTree(CompletionContext{}) {
		if item.Name == "/teams" {
			t.Fatal("obsolete alias")
		}
	}
	m.handleSlashCommand("/teams")
	if m.overlay == overlayTeams {
		t.Fatal("obsolete command still active")
	}
	m.handleSlashCommand("/team create")
	if m.overlay != overlayTeams || !m.teamPicker.adding {
		t.Fatal("missing team setup")
	}
	old := m.orch.Paths.TeamDir()
	regPress(m, "Field Lab", tea.KeyEnter, "../escape", tea.KeyEnter)
	if m.teamPicker.problem == "" || m.teamPicker.step != 1 {
		t.Fatal("invalid directory accepted")
	}
	regPress(m, tea.KeyCtrlU, "custom", tea.KeyEnter)
	if m.teamPicker.step != 2 || !strings.Contains(m.renderTeamPicker(120, 40), "Field Lab") {
		t.Fatal(m.teamPicker.problem)
	}
	regPress(m, tea.KeyCtrlB, tea.KeyEsc)
	if m.overlay != overlayNone || m.orch.Paths.TeamDir() != old || len(config.LoadGlobalSettings().RegisteredTeams) != 1 {
		t.Fatal("cancel changed registration")
	}
	m.handleSlashCommand("/team create")
	regPress(m, "Field Lab", tea.KeyEnter, "custom", tea.KeyEnter)
	regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	if m.teamPicker.step != setupReview {
		t.Fatal("missing review")
	}
	shortcutStep(t, m, tea.KeyEnter)
	if m.mode != modeOnboarding || filepath.Base(m.orch.Paths.TeamDir()) != "custom" {
		t.Fatal("custom path not applied")
	}
}

func TestRelaySetupSteps(t *testing.T) {
	base, _ := fixtures.GitService(t)
	m := regModel(t)
	m.handleSlashCommand("/team")
	regPress(m, "r", "file:///invalid", tea.KeyEnter)
	f := m.gitCredentials
	if f == nil || f.problem == "" || f.cursor != 0 {
		t.Fatal("invalid URL accepted")
	}
	regPress(m, tea.KeyCtrlU, base+"/relay.git", tea.KeyEnter, "tester", tea.KeyEnter, tea.KeyEnter)
	if f.problem == "" || f.cursor != 2 {
		t.Fatal("missing PAT accepted on a new remote")
	}
	regPress(m, "fixture-only", tea.KeyEnter, "test channel")
	if f.cursor != 3 {
		t.Fatal(f.cursor, f.problem)
	}
	for _, key := range []tea.KeyType{tea.KeyEnter, tea.KeyCtrlB, tea.KeyShiftTab, tea.KeyEnter, tea.KeyEnter} {
		view := m.renderActiveOverlay(80, 24)
		if strings.Contains(view, "fixture-only") || strings.Contains(view, "test channel") || strings.Contains(view, "relay.git") || strings.Contains(view, "tester") {
			t.Fatal("unmasked secret")
		}
		regPress(m, key)
	}
	if f.cursor != 4 {
		t.Fatal("review missing")
	}
	pat, psk := f.token, f.psk
	regPress(m, tea.KeyEsc)
	if !bytes.Equal(pat, make([]byte, len(pat))) || !bytes.Equal(psk, make([]byte, len(psk))) || m.orch.Paths.LoadTeamSettings().MeshRelayURL != "" {
		t.Fatal("cancel retained secrets or saved setup")
	}
	m.handleSlashCommand("/team relay " + base + "/relay.git")
	regPress(m, tea.KeyEnter, "tester", tea.KeyEnter, "fixture-only", tea.KeyEnter, "test", tea.KeySpace, "channel", tea.KeyEnter)
	f = m.gitCredentials
	pat, psk = f.token, f.psk
	cmd := m.handleTeamGitCredentialKey(regKey(tea.KeyEnter))
	if cmd == nil || m.gitCredentials != nil {
		t.Fatal("missing save")
	}
	result := cmd().(cmdOutputMsg)
	if result.text != uiText("relay_configured_and_team_manifest_published") {
		t.Fatal(result.text)
	}
	if !bytes.Equal(pat, make([]byte, len(pat))) || !bytes.Equal(psk, make([]byte, len(psk))) {
		t.Fatal("save retained secrets")
	}
	if seed, err := mesh.GetOrCreateSeed(m.orch.Paths, m.orch.Keystore, ""); err != nil || seed != "test channel" {
		t.Fatal("missing PSK", err)
	}
	if err := mesh.ConfigureRelay(m.orch.Paths, m.orch.Keystore, base+"/relay.git", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := mesh.ConfigureRelay(m.orch.Paths, m.orch.Keystore, base+"/other.git", "", nil, nil); err == nil {
		t.Fatal("reused PAT on another remote")
	}
	if url, _ := mesh.RelayRemote(m.orch.Paths, m.orch.Keystore, ""); url != base+"/relay.git" {
		t.Fatal("changed relay")
	}
}

func TestTeamPSKWriteOnly(t *testing.T) {
	m := regModel(t)
	const key = "fixture-channel-only"
	n, h := len(m.items), len(m.history)
	for _, prefix := range []string{"/team psk ", "/TEAMS PSK ", "/team PSK\n"} {
		m.input.SetValue(prefix + key)
		if strings.Contains(m.View(), key) {
			t.Fatal("inline key rendered")
		}
		m.resetActiveInput()
		m.handleChatSubmit(prefix+key, nil)
		if len(m.history) != h || len(m.items) != n || m.gitCredentials != nil || strings.Contains(m.toastText, key) {
			t.Fatal("inline key accepted or retained")
		}
	}
	for _, cancel := range []bool{true, false} {
		m.handleChatSubmit("/team psk", nil)
		regPress(m, tea.KeyCtrlB, tea.KeyEnter)
		f := m.gitCredentials
		if f == nil || f.cursor != 3 || f.problem == "" {
			t.Fatal("missing blank key guard")
		}
		for _, invalid := range []string{"first\nsecond", strings.Repeat("x", 4097)} {
			m.handleTeamGitCredentialKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(invalid), Paste: true})
			regPress(m, tea.KeyEnter)
			if f.cursor != 3 || !f.invalidPSK || len(f.psk) != 0 {
				t.Fatal("invalid key not rejected")
			}
			regPress(m, tea.KeyCtrlU)
		}
		regPress(m, key)
		buf := f.psk
		if len(buf) == 0 || strings.Contains(m.renderActiveOverlay(80, 24), key) {
			t.Fatal("unmasked entry")
		}
		regPress(m, tea.KeyEnter)
		if f.cursor != 4 || strings.Contains(m.renderActiveOverlay(80, 24), key) {
			t.Fatal("unsafe review")
		}
		if cancel {
			regPress(m, tea.KeyEsc)
		} else {
			cmd := m.handleTeamGitCredentialKey(tea.KeyMsg{Type: tea.KeyEnter})
			if cmd == nil || cmd().(cmdOutputMsg).text != uiText("updated_channel_psk") {
				t.Fatal("save failed")
			}
			if got, err := mesh.GetOrCreateSeed(m.orch.Paths, m.orch.Keystore, ""); err != nil || got != key {
				t.Fatal("wrong stored key")
			}
		}
		if !bytes.Equal(buf, make([]byte, len(buf))) || m.gitCredentials != nil || len(m.history) != h || len(m.items) != n {
			t.Fatal("secret form not cleared")
		}
	}
}

func TestTeamSetupIdentityAndRemotes(t *testing.T) {
	fixtures.PrivateGit(t)
	m := regModel(t)
	m.handleSlashCommand("/team")
	regPress(m, "n", "Studio", tea.KeyEnter, tea.KeyEnter, "Independent design team", tea.KeyEnter, "https://user:secret@example.test/team", tea.KeyEnter)
	if m.teamPicker.step != setupTeamURL || m.teamPicker.problem == "" {
		t.Fatal("accepted embedded credential")
	}
	regPress(m, tea.KeyCtrlU, "https://example.test/team.git", tea.KeyEnter, "studio-user", tea.KeyEnter, "team-test-token")
	if strings.Contains(m.renderTeamPicker(120, 40), "team-test-token") {
		t.Fatal("unmasked PAT")
	}
	teamToken := m.teamPicker.remotes[0].token
	regPress(m, tea.KeyEnter, "https://example.test/team", tea.KeyEnter)
	if m.teamPicker.step != setupWorkspaceURL || m.teamPicker.problem == "" {
		t.Fatal("accepted duplicate repository")
	}
	regPress(m, tea.KeyCtrlU, "https://example.test/work.git", tea.KeyEnter, "work-user", tea.KeyEnter, "work-test-token", tea.KeyEnter)
	workspaceToken := m.teamPicker.remotes[1].token
	review := m.renderTeamPicker(120, 40)
	if m.teamPicker.step != setupReview || strings.Contains(review, "test-token") || strings.Contains(review, "example.test") || strings.Contains(review, "-user") || !strings.Contains(review, "Independent design team") {
		t.Fatal("unsafe or incomplete review")
	}
	shortcutStep(t, m, tea.KeyEnter)
	if m.mode != modeOnboarding {
		t.Fatal(m.teamPicker.problem)
	}
	paths, ks := m.orch.Paths, m.orch.Keystore
	team := paths.TeamDir()
	if b, err := os.ReadFile(filepath.Join(team, "README.md")); err != nil || string(b) != "Independent design team" {
		t.Fatal(err, string(b))
	}
	url, user := teamgit.TeamGitRemote(paths, ks, team)
	if user != "studio-user" || url != "https://example.test/team.git" {
		t.Fatal(user, url)
	}
	pat, err := gitauth.GetToken(ks, "git_pat_"+config.TeamTagForDir(team), url)
	defer clear(pat)
	if err != nil || string(pat) != "team-test-token" {
		t.Fatal("team token missing", err)
	}
	ws := gitrepo.WorkspaceRemoteSettings(t.Context(), paths, ks, team)
	if !ws.HasPAT || ws.Username != "work-user" || ws.URL != "https://example.test/work.git" {
		t.Fatal(ws)
	}
	for _, token := range [][]byte{teamToken, workspaceToken} {
		if len(token) == 0 || !bytes.Equal(token, make([]byte, len(token))) {
			t.Fatal("token buffer not cleared")
		}
	}
}

func TestTeamSetupSkipAndCancel(t *testing.T) {
	fixtures.PrivateGit(t)
	m := regModel(t)
	m.handleSlashCommand("/team")
	regPress(m, "n", "Cancel", tea.KeyEnter, tea.KeyEnter, tea.KeyEnter, "https://example.test/team", tea.KeyEnter, tea.KeyEnter, "cancel-token")
	token := m.teamPicker.remotes[0].token
	regPress(m, tea.KeyEsc)
	if len(token) == 0 || !bytes.Equal(token, make([]byte, len(token))) {
		t.Fatal("cancel retained token")
	}
	regPress(m, "n", "Optional", tea.KeyEnter, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter, "https://example.test/public.git", tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	if m.mode != modeOnboarding {
		t.Fatal(m.teamPicker.problem)
	}
	ts := m.orch.Paths.LoadTeamSettings()
	if ts.RemoteURL != "" || ts.WorkspaceRemote != "https://example.test/public.git" {
		t.Fatal(ts.RemoteURL, ts.WorkspaceRemote)
	}
}

func TestTeamSetupPreservesExistingIdentity(t *testing.T) {
	m := regModel(t)
	original := m.orch.Paths.TeamDir()
	dir := t.TempDir()
	file := filepath.Join(dir, "README.md")
	if err := os.WriteFile(file, []byte("Original"), 0600); err != nil {
		t.Fatal(err)
	}
	m.handleSlashCommand("/team")
	regPress(m, "n", "Imported", tea.KeyEnter, dir, tea.KeyEnter, "Replacement", tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	if m.teamPicker.problem == "" || m.orch.Paths.TeamDir() != original {
		t.Fatal("overwrite was not blocked")
	}
	regPress(m, tea.KeyCtrlU, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	if m.mode != modeOnboarding {
		t.Fatal(m.teamPicker.problem)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "Original" {
		t.Fatal(err, string(got))
	}
}

func TestTeamPublicRemoteWarnings(t *testing.T) {
	m := regModel(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	url := server.URL + "/repo.git"
	m.handleSlashCommand("/team")
	regPress(m, "n", "Private only", tea.KeyEnter, tea.KeyEnter, tea.KeyEnter, url, tea.KeyEnter, tea.KeyEnter)
	if m.teamPicker.step != setupTeamURL || m.teamPicker.problem == "" {
		t.Fatal("public team must stay blocked")
	}
	regPress(m, tea.KeyEsc, tea.KeyEsc)
	m.handleSlashCommand("/team relay " + url)
	regPress(m, tea.KeyEnter)
	f := m.gitCredentials
	if f == nil || f.cursor != 0 || f.problem == "" {
		t.Fatal("missing relay warning")
	}
	regPress(m, tea.KeyEnter)
	if f.cursor != 1 {
		t.Fatal("relay warning should allow explicit continuation", f.problem)
	}
}

func TestEditTeamFromPicker(t *testing.T) {
	m := regModel(t)
	dir := m.orch.Paths.TeamDir()
	m.handleSlashCommand("/team")
	regPress(m, "e", tea.KeyCtrlU, "New name", tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	regPress(m, "New purpose", tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	if m.teamPicker.step != setupReview {
		t.Fatal(m.teamPicker.step, m.teamPicker.problem)
	}
	cmd := m.teamPickerKey(regKey(tea.KeyEnter))
	if cmd == nil {
		t.Fatal("missing save")
	}
	m.Update(cmd())
	if m.teamPicker.teams[m.overlayCursor].Name != "New name" || !strings.Contains(m.renderTeamPicker(120, 30), "New name") {
		t.Fatal("stale picker after rename")
	}
	data, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil || !strings.Contains(string(data), "New purpose") || m.orch.Paths.TeamDir() != dir || m.orch.Paths.TeamName() != "New name" || m.teamPicker.adding {
		t.Fatal(err, m.orch.Paths.TeamName(), m.teamPicker.problem)
	}
}

func TestEditTeamCredentials(t *testing.T) {
	fixtures.PrivateGit(t)
	m := regModel(t)
	paths, ks := m.orch.Paths, m.orch.Keystore
	dir := paths.TeamDir()
	url, workspace := "https://example.test/team.git", "https://example.test/work.git"
	if err := teamgit.SaveTeamGitRemote(paths, ks, url, "tester", []byte("original-token"), dir); err != nil {
		t.Fatal(err)
	}
	if err := gitrepo.SaveWorkspaceRemote(t.Context(), paths, ks, dir, workspace, "writer", []byte("original-work-token")); err != nil {
		t.Fatal(err)
	}
	open := func() {
		m.handleSlashCommand("/team")
		regPress(m, "e", tea.KeyEnter)
		shortcutStep(t, m, tea.KeyEnter)
		p := &m.teamPicker
		if p.step != setupIdentity || p.remotes[0].fields[0].Value() != url || p.remotes[1].fields[0].Value() != workspace || p.remotes[1].fields[1].Value() != "writer" {
			t.Fatal("defaults", p.step, p.problem)
		}
		regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
		if p.step != setupTeamPAT || len(p.remotes[0].token) != 0 || strings.Contains(m.renderTeamPicker(120, 40), "original-token") {
			t.Fatal("PAT exposed or wrong step")
		}
	}
	finish := func(want string) {
		regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
		if m.teamPicker.step != setupReview {
			t.Fatal(m.teamPicker.step, m.teamPicker.problem)
		}
		shortcutStep(t, m, tea.KeyEnter)
		if m.teamPicker.adding {
			t.Fatal(m.teamPicker.problem)
		}
		token, err := gitauth.GetToken(ks, "git_pat_"+config.TeamTagForDir(dir), url)
		defer clear(token)
		if err != nil || string(token) != want || !gitrepo.WorkspaceRemoteSettings(t.Context(), paths, ks, dir).HasPAT {
			t.Fatal("wrong credentials", err)
		}
	}
	open()
	finish("original-token")
	open()
	regPress(m, "new-token")
	buf := m.teamPicker.remotes[0].token
	finish("new-token")
	if !bytes.Equal(buf, make([]byte, len(buf))) {
		t.Fatal("uncleared replacement")
	}
	open()
	regPress(m, tea.KeyCtrlB, tea.KeyCtrlB, tea.KeyCtrlU, "https://example.test/other.git", tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	if m.teamPicker.step != setupTeamPAT || m.teamPicker.problem == "" {
		t.Fatal("changed URL kept saved PAT")
	}
	regPress(m, tea.KeyEsc)
}

func TestTeamEditFolderAndWorkspace(t *testing.T) {
	m := regModel(t)
	paths, ks := m.orch.Paths, m.orch.Keystore
	from := paths.TeamDir()
	to := filepath.Join(t.TempDir(), "other-folder")
	if err := os.Mkdir(to, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(to, "README.md"), []byte("Other purpose"), 0600); err != nil {
		t.Fatal(err)
	}
	m.handleSlashCommand("/team")
	regPress(m, "e", tea.KeyEnter, tea.KeyCtrlU, to)
	shortcutStep(t, m, tea.KeyEnter)
	if m.teamPicker.identity.Value() != "Other purpose" {
		t.Fatal(m.teamPicker.problem)
	}
	regPress(m, tea.KeyEnter, tea.KeyEnter, "https://example.test/work.git", tea.KeyEnter, "author", tea.KeyEnter, "workspace-token", tea.KeyEnter)
	if m.teamPicker.step != setupReview {
		t.Fatal(m.teamPicker.step, m.teamPicker.problem)
	}
	shortcutStep(t, m, tea.KeyEnter)
	if paths.TeamDir() != to {
		t.Fatal("active folder unchanged", m.teamPicker.problem)
	}
	if _, err := os.Stat(from); err != nil {
		t.Fatal(err)
	}
	ws := gitrepo.WorkspaceRemoteSettings(t.Context(), paths, ks, to)
	if !ws.HasPAT || ws.Username != "author" {
		t.Fatal("workspace setup failed")
	}
	m.handleSlashCommand("/team")
	regPress(m, "e", tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter, tea.KeyCtrlU, "replacement", tea.KeyEnter, "different-token", tea.KeyEnter)
	if m.teamPicker.step != setupReview {
		t.Fatal(m.teamPicker.step, m.teamPicker.problem)
	}
	shortcutStep(t, m, tea.KeyEnter)
	ws = gitrepo.WorkspaceRemoteSettings(t.Context(), paths, ks, to)
	if !ws.HasPAT || ws.Username != "replacement" {
		t.Fatal("workspace edit failed", m.teamPicker.problem)
	}
}

func TestTeamReviewSaveAndRestore(t *testing.T) {
	base, root := fixtures.GitService(t)
	seed := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(seed, "init", "-b", "main")
	if err := os.Mkdir(filepath.Join(seed, "agents"), 0700); err != nil {
		t.Fatal(err)
	}
	for f, data := range map[string]string{"agents/Theo.json": `{"name":"Theo"}`, "README.md": "Remote purpose"} {
		if err := os.WriteFile(filepath.Join(seed, f), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git(seed, "add", ".")
	git(seed, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "initial")
	git(seed, "push", filepath.Join(root, "team.git"), "main")
	head := git(seed, "rev-parse", "HEAD")
	for _, action := range []string{"save", "restore", "occupied", "local"} {
		t.Run(action, func(t *testing.T) {
			m := regModel(t)
			prior := m.orch.Paths.TeamDir()
			dir := filepath.Join(t.TempDir(), "bravo")
			if action == "occupied" {
				dir = seed
			}
			m.handleSlashCommand("/team")
			regPress(m, "n", "Bravo", tea.KeyEnter, dir, tea.KeyEnter, "Draft purpose", tea.KeyEnter)
			if action == "local" {
				regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyDown)
				if m.teamPicker.canRestore() || m.teamPicker.restore || m.teamPicker.step != setupReview {
					t.Fatal("local team offered Restore")
				}
				return
			}
			url := base + "/team.git"
			regPress(m, url, tea.KeyEnter, "tester", tea.KeyEnter, "fake-test-token", tea.KeyEnter, tea.KeyEnter)
			p := &m.teamPicker
			if !p.canRestore() || p.restore {
				t.Fatal("review", p.step, p.problem)
			}
			if action != "save" {
				regPress(m, tea.KeyDown)
			}
			view := m.renderTeamPicker(100, 30)
			if !strings.Contains(view, "Restore") || !strings.Contains(view, "Save Team") || strings.Contains(view, "fake-test-token") {
				t.Fatal("invalid review", view)
			}
			token := p.remotes[0].token
			shortcutStep(t, m, tea.KeyEnter)
			if !bytes.Equal(token, make([]byte, len(token))) {
				t.Fatal("token retained")
			}
			if action == "occupied" {
				if p.problem == "" || prior != m.orch.Paths.TeamDir() || git(seed, "status", "--porcelain") != "" {
					t.Fatal("accepted occupied destination")
				}
				return
			}
			if m.orch.Paths.TeamDir() != dir {
				t.Fatal("switch failed", p.problem)
			}
			if action == "save" {
				if m.mode != modeOnboarding || m.orch.ActiveAgent().Name != "" {
					t.Fatal("Save Team unexpectedly restored agents")
				}
				return
			}
			if m.mode == modeOnboarding || m.orch.ActiveAgent().Name != "Theo" {
				t.Fatal("restore did not open Theo")
			}
			if raw, err := os.ReadFile(filepath.Join(dir, "README.md")); err != nil || string(raw) != "Remote purpose" {
				t.Fatal("wrong identity")
			}
			if git(dir, "rev-parse", "HEAD") != head || git(dir, "remote", "get-url", "origin") != url {
				t.Fatal("restore changed history or origin")
			}
			pat, err := gitauth.GetToken(m.orch.Keystore, "git_pat_"+config.TeamTagForDir(dir), url)
			defer clear(pat)
			if err != nil || string(pat) != "fake-test-token" {
				t.Fatal("missing credential", err)
			}
		})
	}
}

func TestToolPolicyWarningAfterKeyringLoss(t *testing.T) {
	m := regModel(t)
	o := m.orch
	agent := config.DefaultAgentConfig("Theo")
	agent.DisableAllTools = true
	if err := o.Agents.SaveAgent(agent); err != nil {
		t.Fatal(err)
	}
	o.Agents.LoadAgents()
	if msg := o.Agents.TakeToolPolicyNotice(); msg != "" {
		t.Fatal("deliberate deny-all reported as missing", msg)
	}
	if err := o.Keystore.ResetFallbackKeystore("test replacement"); err != nil {
		t.Fatal(err)
	}
	o.Agents.LoadAgents()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	o.Agents.LoadAgents()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	count := 0
	for _, item := range m.items {
		if log, ok := item.(*SystemLogItem); ok && strings.Contains(log.Text, "Ctrl+O") && strings.Contains(log.Text, "Rita") && strings.Contains(log.Text, "Theo") {
			count++
		}
	}
	if count != 1 {
		t.Fatal("expected exactly one notice", count)
	}
	for _, agent := range o.Agents.AllAgents() {
		if !agent.DisableAllTools {
			t.Fatal("automatic grant", agent.Name)
		}
	}
	policies, _, err := o.Keystore.ReadToolPolicies(o.Paths.TeamDir())
	if err != nil || len(policies) != 0 {
		t.Fatal("warning restored permissions", err)
	}
}

func TestOAuthStatusWithoutAgentMarker(t *testing.T) {
	m := regModel(t)
	theo := config.DefaultAgentConfig("Theo")
	theo.BaseURL = llm.ChatGPTCodexBaseURL
	if err := m.orch.Agents.SaveAgent(theo); err != nil {
		t.Fatal(err)
	}
	if err := m.orch.OAuth.SaveToken(llm.ChatGPTToken{AccessToken: "test-bearer", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	m.handleSlashCommand("/edit Theo list")
	log, ok := m.items[len(m.items)-1].(*SystemLogItem)
	if !ok || !strings.Contains(log.Text, uiText("oauth")+" · "+uiText("status_set")) || strings.Contains(log.Text, "test-bearer") {
		t.Fatal("incorrect OAuth credential status")
	}
}

func TestTeamPickerMoveFolder(t *testing.T) {
	m := regModel(t)
	SetIPhoneMode(true)
	defer SetIPhoneMode(false)
	o := m.orch
	src := filepath.Join(config.SysDir(), "teams", "blueangels")
	dst := filepath.Join(filepath.Dir(src), "darkstar")
	if err := o.CreateTeam(src, "BlueAngels"); err != nil {
		t.Fatal(err)
	}
	a := config.DefaultAgentConfig("Leila")
	a.Model = "original"
	a.SetToolPermission("read", config.ToolSafe)
	if err := o.Agents.SaveAgent(a); err != nil {
		t.Fatal(err)
	}
	o.SelectAgent("Leila")
	if err := o.Keystore.SetAgentAPIKey("Leila", false, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := o.Keystore.UpdateManagedSecret(src, "example", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("Existing purpose"), 0600); err != nil {
		t.Fatal(err)
	}
	workspace, sessionID := o.Paths.WorkspaceDir(), o.Sessions.CurrentSessionID()
	m.handleSlashCommand("/team")
	regPress(m, "e", tea.KeyCtrlU, "Darkstar", tea.KeyEnter, tea.KeyCtrlU, "darkstar")
	shortcutStep(t, m, tea.KeyEnter)
	if m.teamPicker.identity.Value() != "Existing purpose" {
		t.Fatal(m.teamPicker.problem)
	}
	regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("moved before save")
	}
	if m.teamPicker.step != setupReview || !strings.Contains(m.renderTeamPicker(160, 32), "Enter moves") {
		t.Fatal(m.teamPicker.problem)
	}
	shortcutStep(t, m, tea.KeyEnter)
	if o.Paths.TeamDir() != dst || o.Paths.WorkspaceDir() != workspace || o.Sessions.CurrentSessionID() != sessionID {
		t.Fatal("move failed", m.teamPicker.problem, o.Paths.TeamDir())
	}
	if m.teamPicker.teams[m.overlayCursor].Name != "Darkstar" || strings.Contains(m.renderTeamPicker(160, 32), "BlueAngels") {
		t.Fatal("stale picker")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("source still present", err)
	}
	if err := o.DB.FlushWAL(); err != nil {
		t.Fatal(err)
	}
	if o.Keystore.GetAgentAPIKey("Leila", false) != "fixture" {
		t.Fatal("credential missing")
	}
	if got, err := o.Keystore.ManagedSecretNames(dst); err != nil || len(got) != 1 {
		t.Fatal("secret missing", err)
	}
	if config.TeamTagForDir(src) == config.TeamTagForDir(dst) {
		t.Fatal("old folder retained credential access")
	}
	reopened := config.NewPaths("")
	if reopened.TeamDir() != dst || reopened.TeamName() != "Darkstar" || reopened.WorkspaceDir() != workspace {
		t.Fatal("incorrect paths after restart")
	}
	keys := config.NewKeystore(reopened, false)
	if err := keys.Unlock("test password"); err != nil {
		t.Fatal(err)
	}
	profiles := session.NewAgentManager(reopened, keys)
	if got, ok := profiles.GetAgent("Leila"); !ok || got.Model != "original" || got.ToolPermission("read") != config.ToolSafe || keys.GetAgentAPIKey("Leila", false) != "fixture" {
		t.Fatal("lost agent settings on restart")
	}
}

func TestMoveInactiveTeamAndRefuseNewCollision(t *testing.T) {
	m := regModel(t)
	o := m.orch
	src := o.Paths.TeamDir()
	dst := filepath.Join(filepath.Dir(src), "moved")
	other := filepath.Join(filepath.Dir(src), "other")
	if err := o.CreateTeam(other, "Other"); err != nil {
		t.Fatal(err)
	}
	m.handleSlashCommand("/team")
	regPress(m, tea.KeyUp, "e", tea.KeyEnter, tea.KeyCtrlU, "moved")
	shortcutStep(t, m, tea.KeyEnter)
	regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	if err := os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	shortcutStep(t, m, tea.KeyEnter)
	if m.teamPicker.problem == "" || o.Paths.TeamDir() != other {
		t.Fatal("accepted changed destination")
	}
	if _, err := os.Stat(filepath.Join(src, "agents", "Rita.json")); err != nil {
		t.Fatal(err)
	}
	regPress(m, tea.KeyEsc, "e", tea.KeyEnter, tea.KeyCtrlU, "renamed")
	shortcutStep(t, m, tea.KeyEnter)
	regPress(m, tea.KeyEnter, tea.KeyEnter, tea.KeyEnter)
	shortcutStep(t, m, tea.KeyEnter)
	if o.Paths.TeamDir() != other || config.LoadGlobalSettings().ActiveTeamDir != other || m.teamPicker.teams[m.overlayCursor].Path != filepath.Join(filepath.Dir(src), "renamed") {
		t.Fatal("wrong active team or picker", m.teamPicker.problem)
	}
}

func TestRepositoryDetailsStayOutOfViews(t *testing.T) {
	m := regModel(t)
	const remote = "https://example.test/hidden-repo.git"
	const user = "private-user"
	check := func(view string) {
		t.Helper()
		if strings.Contains(view, "example.test") || strings.Contains(view, "hidden-repo") || strings.Contains(view, user) {
			t.Fatal("repository details visible")
		}
	}
	for _, kind := range []string{"git", "workspace", "relay", "remote"} {
		f := newGitCredentialForm(kind, remote, user)
		for i := range 2 {
			f.fields[i].Focus()
			f.fields[i].SetCursor(3)
			check(m.modalInputView(&f.fields[i], 100))
			rows, _ := m.renderGitForm(f, 100)
			check(strings.Join(rows, "\n"))
		}
		if f.fields[0].Value() != remote || f.fields[1].Value() != user {
			t.Fatal("mask changed the stored values")
		}
	}
	g := &ideGit{tab: gitRemote}
	g.snapshot.Remote = remote
	rows, _ := m.renderGitTab(g, 100, 15)
	if !strings.Contains(strings.Join(rows, "\n"), remote) {
		t.Fatal("ordinary Git remote was masked")
	}
	g.snapshot.ManagedRemote = true
	rows, _ = m.renderGitTab(g, 100, 15)
	check(strings.Join(rows, "\n"))
	before := len(m.history)
	m.handleChatSubmit("/settings mesh_relay_url "+remote, nil)
	if config.LoadGlobalSettings().MeshRelayURL != remote || len(m.history) != before {
		t.Fatal("relay URL was dropped or entered recall history")
	}
	check(formatAllGlobalSettings(m.orch.Keystore, nil))
	for _, spec := range globalSettingSpecs {
		if spec.key == "mesh_relay_url" {
			node := spec.completion(config.LoadGlobalSettings())
			check(node.Desc)
			for _, child := range node.Children {
				check(child.Desc)
			}
		}
	}
}
