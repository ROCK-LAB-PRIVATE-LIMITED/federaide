package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/i18n"
)

var workspaceGitMu sync.Mutex

var defaultWorkspaceAllowlist = strings.Fields(
	".c .cc .cpp .cs .css .go .h .hpp .html .java .js .jsx .kt .lua .md .php .py .rb .rs .sh .sql .swift .ts .tsx .vue .zig " +
		"CMakeLists.txt Cargo.lock Cargo.toml Dockerfile Makefile go.mod go.sum package.json package-lock.json pyproject.toml requirements.txt tsconfig.json")
var workspaceRule = regexp.MustCompile(`^(\.[a-zA-Z0-9]+|[a-zA-Z0-9][a-zA-Z0-9_.-]*)$`)
var workspaceIgnoredDirs = strings.Fields("build coverage dist node_modules target vendor venv __pycache__")

func WorkspaceAllowlist(settings config.TeamSettings) []string {
	if len(settings.WorkspaceAllowlist) == 0 {
		return slices.Clone(defaultWorkspaceAllowlist)
	}
	return slices.Clone(settings.WorkspaceAllowlist)
}

func SetWorkspaceAllowlist(paths *config.Paths, team string, rules []string) error {
	workspaceGitMu.Lock()
	defer workspaceGitMu.Unlock()
	for _, rule := range rules {
		if !workspaceRule.MatchString(rule) {
			return errors.New(i18n.T("workspace_allowlist_invalid", "Use extensions such as .go and .md or exact filenames such as Makefile."))
		}
	}
	slices.Sort(rules)
	settings := paths.LoadTeamSettingsAt(team)
	settings.WorkspaceAllowlist = slices.Compact(rules)
	if settings.WorkspaceRemote != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		repo, err := workspaceRepo(ctx, team)
		if err != nil {
			return err
		}
		if err := updateWorkspaceExcludes(repo.Root, WorkspaceAllowlist(settings)); err != nil {
			return err
		}
	}
	return paths.SaveTeamSettingsAt(team, settings)
}

func workspaceGitError() error {
	return errors.New(i18n.T("workspace_git_failed", "Could not update the workspace repository."))
}

func workspaceGitDisabled() error {
	return errors.New(i18n.T("workspace_git_disabled", "Configure a workspace repository from Teams to enable Git in this workspace."))
}

func within(root, child string) bool {
	rel, err := filepath.Rel(root, child)
	return err == nil && filepath.IsLocal(rel)
}

func ManagedWorkspaceContains(paths *config.Paths, dir string) bool {
	root := config.WorkspaceForTeam(paths.TeamDir())
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		if realDir, err := filepath.EvalSymlinks(dir); err == nil {
			return within(realRoot, realDir)
		}
	}
	return within(root, filepath.Clean(dir))
}

func workspaceRepo(ctx context.Context, team string) (Repository, error) {
	dir := config.WorkspaceForTeam(team)
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Repository{}, workspaceGitError()
	}
	realTeam, err := filepath.EvalSymlinks(team)
	if err != nil || within(realTeam, realDir) || within(realDir, realTeam) {
		return Repository{}, workspaceGitError()
	}
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil || !info.IsDir() {
		return Repository{}, workspaceGitError()
	}
	repo, err := Open(ctx, dir, false)
	if err != nil || filepath.Clean(repo.Root) != realDir || repo.CommonDir != filepath.Join(realDir, ".git") {
		return Repository{}, workspaceGitError()
	}
	return repo, nil
}

// SameRemote compares repository URLs using the workspace separation rules.
func SameRemote(a, b string) bool {
	normalize := func(remote string) string {
		return strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(remote), "/"), ".git")
	}
	return normalize(a) == normalize(b)
}

func SaveWorkspaceRemote(ctx context.Context, paths *config.Paths, keys *config.Keystore, team, url, username string, token []byte) error {
	return saveWorkspaceRemote(ctx, paths, keys, team, url, username, token, false)
}

// SetupWorkspaceRemote permits deferring credentials for a new team's first
// remote. Changing an existing managed remote still requires credentials.
func SetupWorkspaceRemote(ctx context.Context, paths *config.Paths, keys *config.Keystore, team, url, username string, token []byte) error {
	return saveWorkspaceRemote(ctx, paths, keys, team, url, username, token, true)
}

func saveWorkspaceRemote(ctx context.Context, paths *config.Paths, keys *config.Keystore, team, url, username string, token []byte, setup bool) error {
	defer clear(token)
	workspaceGitMu.Lock()
	defer workspaceGitMu.Unlock()
	settings := paths.LoadTeamSettingsAt(team)
	url = strings.TrimSpace(url)
	if url == "" {
		if settings.WorkspaceRemote != "" {
			if repo, err := workspaceRepo(ctx, team); err == nil && repo.remoteURL(ctx) == settings.WorkspaceRemote {
				if err := repo.Do(ctx, "remote", "remove", "origin"); err != nil {
					return err
				}
				if err := keys.Delete(repo.credentialKey()); err != nil && !errors.Is(err, config.ErrSecretNotFound) {
					return err
				}
			}
		}
		settings.WorkspaceRemote = ""
		return paths.SaveTeamSettingsAt(team, settings)
	}
	target, err := gitauth.ValidateRemoteURL(url)
	if err != nil {
		return err
	}
	teamRemote := settings.RemoteURL
	if teamRemote == "" {
		if teamRepo, err := Open(ctx, team, false); err == nil && teamRepo.Root != "" {
			if realTeam, err := filepath.EvalSymlinks(team); err == nil && teamRepo.Root == realTeam {
				teamRemote = teamRepo.remoteURL(ctx)
			}
		}
	}
	relay := settings.MeshRelayURL
	if relay == "" {
		relay = config.LoadGlobalSettings().MeshRelayURL
	}
	if SameRemote(target, teamRemote) || SameRemote(target, relay) {
		return errors.New(i18n.T("workspace_git_separate_remote", "Choose a repository separate from the team and relay repositories."))
	}
	for _, other := range config.LoadGlobalSettings().RegisteredTeams {
		if config.ExpandPath(other.Path) != team && SameRemote(target, paths.LoadTeamSettingsAt(other.Path).WorkspaceRemote) {
			return errors.New(i18n.T("workspace_git_separate_remote", "Choose a repository separate from the team and relay repositories."))
		}
	}
	if !(setup && settings.WorkspaceRemote == "") && settings.WorkspaceRemote != target && (strings.TrimSpace(username) == "" || len(bytes.TrimSpace(token)) == 0) {
		return errors.New(i18n.T("workspace_git_credentials", "Enter the workspace repository username and PAT."))
	}
	dir := config.WorkspaceForTeam(team)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return workspaceGitError()
	}
	realDir, err := filepath.EvalSymlinks(dir)
	realTeam, teamErr := filepath.EvalSymlinks(team)
	if err != nil || teamErr != nil || within(realTeam, realDir) || within(realDir, realTeam) {
		return workspaceGitError()
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
		if err := (Repository{Root: dir}).Do(ctx, "init", "-b", "main"); err != nil {
			return err
		}
	}
	repo, err := workspaceRepo(ctx, team)
	if err != nil {
		return err
	}
	if username == "" && settings.WorkspaceRemote == target {
		if prior, err := repo.RemoteSettings(ctx, keys); err == nil {
			username = prior.Username
		}
	}
	if err := updateWorkspaceExcludes(dir, WorkspaceAllowlist(settings)); err != nil {
		return err
	}
	if err := repo.SaveRemote(ctx, keys, target, username, token, false); err != nil {
		return err
	}
	settings.WorkspaceRemote = target
	return paths.SaveTeamSettingsAt(team, settings)
}

func WorkspaceRemoteSettings(ctx context.Context, paths *config.Paths, keys *config.Keystore, team string) RemoteSettings {
	settings := paths.LoadTeamSettingsAt(team)
	if settings.WorkspaceRemote == "" {
		return RemoteSettings{}
	}
	repo, err := workspaceRepo(ctx, team)
	if err != nil {
		return RemoteSettings{URL: settings.WorkspaceRemote}
	}
	result, _ := repo.RemoteSettings(ctx, keys)
	return result
}

func allowedWorkspaceFile(name string, rules []string) bool {
	parts := strings.Split(filepath.ToSlash(name), "/")
	for i, part := range parts {
		if part == "" || strings.HasPrefix(part, ".") || i < len(parts)-1 && slices.Contains(workspaceIgnoredDirs, part) {
			return false
		}
	}
	base := parts[len(parts)-1]
	return slices.Contains(rules, base) || slices.Contains(rules, filepath.Ext(base))
}

func updateWorkspaceExcludes(dir string, rules []string) error {
	info := filepath.Join(dir, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		return err
	}
	file := filepath.Join(info, "exclude")
	old, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	const begin, end = "# BEGIN FEDLITE WORKSPACE\n", "# END FEDLITE WORKSPACE\n"
	before, remainder, found := strings.Cut(string(old), begin)
	if found {
		_, after, _ := strings.Cut(remainder, end)
		before += after
	}
	var block strings.Builder
	block.WriteString(begin + "*\n!*/\n")
	for _, rule := range rules {
		pattern := rule
		if strings.HasPrefix(rule, ".") {
			pattern = "*" + rule
		}
		block.WriteString("!" + pattern + "\n")
	}
	block.WriteString(".*\n")
	for _, name := range workspaceIgnoredDirs {
		block.WriteString(name + "/\n")
	}
	block.WriteString(end)
	return config.AtomicWriteFile(file, []byte(block.String()+before), 0o644)
}

// WorkspaceOperation uses the configured workspace even when /cd points to
// another project. Only explicit workspace actions upload changes.
func WorkspaceOperation(ctx context.Context, paths *config.Paths, keys *config.Keystore, team, action, message string, onAlert func()) error {
	workspaceGitMu.Lock()
	defer workspaceGitMu.Unlock()
	settings := paths.LoadTeamSettingsAt(team)
	if settings.WorkspaceRemote == "" {
		if action == "checkpoint" {
			return nil
		}
		return workspaceGitDisabled()
	}
	repo, err := workspaceRepo(ctx, team)
	if err != nil {
		return err
	}
	if repo.remoteURL(ctx) != settings.WorkspaceRemote {
		return workspaceGitDisabled()
	}
	if action == "checkpoint" || action == "push" || action == "sync" {
		if err := repo.checkpointWorkspace(ctx, WorkspaceAllowlist(settings), keys, team, message); err != nil {
			return err
		}
	}
	if action == "checkpoint" {
		return nil
	}
	branch, err := repo.read(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return err
	}
	branch = strings.TrimSpace(branch)
	if action == "sync" {
		if err := repo.Sync(ctx, keys, "push", settings.WorkspaceRemote, branch, onAlert); err == nil {
			return nil
		}
		if err := repo.Sync(ctx, keys, "pull", settings.WorkspaceRemote, branch, onAlert); err != nil {
			return err
		}
		action = "push"
	}
	if action == "pull" {
		if _, err := repo.read(ctx, "rev-parse", "--verify", "HEAD"); err != nil {
			return repo.pullUnbornWorkspace(ctx, keys, settings.WorkspaceRemote, branch, onAlert)
		}
	}
	return repo.Sync(ctx, keys, action, settings.WorkspaceRemote, branch, onAlert)
}

func (r Repository) pullUnbornWorkspace(ctx context.Context, keys *config.Keystore, url, current string, onAlert func()) error {
	if err := r.Sync(ctx, keys, "fetch", url, "", onAlert); err != nil {
		return err
	}
	refs, err := r.read(ctx, "for-each-ref", "--format=%(refname:lstrip=3)", "refs/remotes/origin")
	if err != nil {
		return err
	}
	branches := strings.Fields(refs)
	branch := ""
	for _, preferred := range []string{current, "main", "master"} {
		if slices.Contains(branches, preferred) {
			branch = preferred
			break
		}
	}
	if branch == "" && len(branches) == 1 {
		branch = branches[0]
	}
	if branch == "" {
		return workspaceGitError()
	}
	if branch != current {
		if err := r.Do(ctx, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
			return err
		}
	}
	if err := r.Do(ctx, "merge", "--ff-only", "refs/remotes/origin/"+branch); err != nil {
		if branch != current {
			_ = r.Do(ctx, "symbolic-ref", "HEAD", "refs/heads/"+current)
		}
		return err
	}
	return nil
}

func (r Repository) checkpointWorkspace(ctx context.Context, rules []string, keys *config.Keystore, team, message string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	git := func(input []byte, args ...string) ([]byte, error) {
		return guardedGit(ctx, r.Root, input, args...).Output()
	}
	raw, err := git(nil, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return workspaceGitError()
	}
	secrets, err := keys.ManagedSecretFilter(team)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	var index, remove bytes.Buffer
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		if entry == "" {
			continue
		}
		if len(entry) < 4 || strings.Contains(entry[:2], "U") || entry[:2] == "AA" || entry[:2] == "DD" {
			return workspaceGitError()
		}
		name := entry[3:]
		allowed := allowedWorkspaceFile(name, rules) && !strings.HasSuffix(name, "/")
		if !allowed || secrets.Contains(name) {
			if entry[0] != '?' && entry[0] != ' ' {
				return errors.New(i18n.T("workspace_git_excluded_staged", "Unstage excluded files before checkpointing the workspace."))
			}
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(name))
		if os.IsNotExist(err) {
			if entry[0] != 'D' && entry[1] == 'D' {
				remove.WriteString(name + "\x00")
			}
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			if entry[0] != '?' && entry[0] != ' ' {
				return workspaceGitError()
			}
			continue
		}
		data, err := root.ReadFile(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		data, err = secrets.RedactFile(data, filepath.Ext(name) == ".json")
		if err != nil {
			return err
		}
		id, err := git(data, "hash-object", "-w", "--stdin")
		if err != nil {
			return workspaceGitError()
		}
		mode := "100644"
		if info.Mode()&0o100 != 0 {
			mode = "100755"
		}
		index.WriteString(mode + " " + strings.TrimSpace(string(id)) + "\t" + name + "\x00")
	}
	if remove.Len() != 0 {
		if _, err := git(remove.Bytes(), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return workspaceGitError()
		}
	}
	if index.Len() != 0 {
		if _, err := git(index.Bytes(), "update-index", "-z", "--index-info"); err != nil {
			return workspaceGitError()
		}
	}
	return r.commitGuarded(ctx, secrets, rules, message, false, true, "FEDERaiDE", false)
}
