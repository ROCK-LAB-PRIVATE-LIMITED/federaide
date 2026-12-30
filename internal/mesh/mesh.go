/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package mesh

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/gitauth"
	"github.com/rock-lab/fedlite/internal/gitrepo"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/termux"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

var relayMu sync.Mutex

func RelayLocalDir(paths *config.Paths, teamDir string) string {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	return config.RelayDirForTeam(teamDir)
}

func GetOrCreateSeed(paths *config.Paths, ks *config.Keystore, teamDir string) (string, error) {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	tag := config.TeamTagForDir(teamDir)
	seed, err := ks.Get("mesh_seed_" + tag)
	if err != nil || strings.TrimSpace(seed) == "" {
		seed, err = ks.Get("federation_user_seed")
	}
	if err != nil || strings.TrimSpace(seed) == "" {
		buf := make([]byte, 32)
		if _, rErr := io.ReadFull(rand.Reader, buf); rErr != nil {
			return "", rErr
		}
		seed = hex.EncodeToString(buf)
		if sErr := ks.Set("mesh_seed_"+tag, seed); sErr != nil {
			return "", sErr
		}
	}
	return strings.TrimSpace(seed), nil
}

// SetTeamPSK replaces the active team's key without reading the old one.
func SetTeamPSK(paths *config.Paths, ks *config.Keystore, secret []byte) error {
	defer clear(secret)
	if ks == nil || ks.NeedsUnlock() {
		return config.ErrKeystoreLocked
	}
	seed := bytes.TrimSpace(secret)
	if len(seed) == 0 {
		return errors.New(i18n.T("psk_required", "Enter a new channel PSK."))
	}
	relayMu.Lock()
	defer relayMu.Unlock()
	return ks.SetSecret("mesh_seed_"+config.TeamTagForDir(paths.TeamDir()), seed)
}

func SetSeed(paths *config.Paths, ks *config.Keystore, seedPhrase, teamDir string) error {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	tag := config.TeamTagForDir(teamDir)
	return ks.Set("mesh_seed_"+tag, strings.TrimSpace(seedPhrase))
}

func RelayRemote(paths *config.Paths, ks *config.Keystore, teamDir string) (relayURL, user string) {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	ts := paths.LoadTeamSettingsAt(teamDir)
	relayURL = strings.TrimSpace(ts.MeshRelayURL)
	if relayURL == "" {
		relayURL = strings.TrimSpace(config.LoadGlobalSettings().MeshRelayURL)
	}
	tag := config.TeamTagForDir(teamDir)
	if ks != nil && !ks.NeedsUnlock() {
		if u, err := ks.Get("mesh_relay_user_" + tag); err == nil && u != "" {
			user = u
		} else {
			user, _ = ks.Get("mesh_relay_user")
		}
	}
	relayURL, _ = gitauth.ValidateRemoteURL(relayURL)
	return relayURL, user
}

func relayToken(ks *config.Keystore, teamDir, target string) []byte {
	if ks == nil || ks.NeedsUnlock() {
		return nil
	}
	p, err := gitauth.GetToken(ks, "mesh_relay_pat_"+config.TeamTagForDir(teamDir), target)
	if err == nil {
		return p
	}
	clear(p)
	global, _ := gitauth.ValidateRemoteURL(config.LoadGlobalSettings().MeshRelayURL)
	if target == "" || target != global {
		return nil
	}
	p, _ = gitauth.GetToken(ks, "mesh_relay_pat", target)
	return p
}

func hasRelayToken(ks *config.Keystore, teamDir, target string) bool {
	p := relayToken(ks, teamDir, target)
	defer clear(p)
	return len(p) != 0
}

func SaveRelayRemote(paths *config.Paths, ks *config.Keystore, relayURL, user string, token []byte, teamDir string) error {
	defer clear(token)
	if ks != nil && ks.NeedsUnlock() {
		return config.ErrKeystoreLocked
	}
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	ts := paths.LoadTeamSettingsAt(teamDir)
	ts.MeshRelayURL = strings.TrimSpace(relayURL)
	if ts.MeshRelayURL != "" {
		var err error
		ts.MeshRelayURL, err = gitauth.ValidateRemoteURL(relayURL)
		if err != nil {
			return err
		}
	}
	if err := paths.SaveTeamSettingsAt(teamDir, ts); err != nil {
		return err
	}

	tag := config.TeamTagForDir(teamDir)
	if ks != nil && !ks.NeedsUnlock() {
		if strings.TrimSpace(user) != "" {
			if err := ks.Set("mesh_relay_user_"+tag, strings.TrimSpace(user)); err != nil {
				return err
			}
		}
		if err := gitauth.SaveToken(ks, "mesh_relay_pat_"+tag, ts.MeshRelayURL, token); err != nil {
			return err
		}
	}
	return nil
}

// DeriveSigningKey derives deterministic RFC 8032 Ed25519 keys via HKDF-SHA256
// matching team_mesh.py derive_keys byte-for-byte.
func DeriveSigningKey(seed string) (ed25519.PublicKey, ed25519.PrivateKey, string, error) {
	r := hkdf.New(sha256.New, []byte(seed), []byte("FEDERaiDE-Team-Mesh-Salt-v1"), []byte("team-keys"))
	keyMaterial := make([]byte, 64)
	if _, err := io.ReadFull(r, keyMaterial); err != nil {
		return nil, nil, "", err
	}
	priv := ed25519.NewKeyFromSeed(keyMaterial[:32])
	pub := priv.Public().(ed25519.PublicKey)
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, nil, "", err
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	return pub, priv, pemStr, nil
}

func runRelayGit(dir string, env []string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if env != nil {
		cmd.Env = env
	}
	termux.PrepareGit(ctx, cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runRelayRemote(ks *config.Keystore, teamDir, dir, remoteURL, user string, onAlert func(string), timeout time.Duration, args []string, trailing ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	pat := relayToken(ks, teamDir, remoteURL)
	defer clear(pat)
	if len(pat) == 0 {
		return "", fmt.Errorf("%s", i18n.T("git_token_missing", "Git token is unavailable in the keyring."))
	}
	return gitauth.RunRemote(ctx, dir, remoteURL, user, pat, func() {
		if onAlert != nil {
			onAlert(gitauth.CompromisedMessage())
		}
	}, args, trailing...)
}

func SyncRelayRepo(paths *config.Paths, ks *config.Keystore, teamDir string, onAlert func(string)) bool {
	relayMu.Lock()
	defer relayMu.Unlock()
	return syncRelayRepoLocked(paths, ks, teamDir, onAlert)
}

// Fetch all heads so an empty relay is distinguishable from a failed fetch.
// A clone made before the first publication may have a different local
// branch name from the first publisher.
func refreshRelay(ks *config.Keystore, teamDir, dir, remote, user string, alert func(string)) (string, bool) {
	git := func(args ...string) (string, error) {
		out, err := runRelayGit(dir, nil, 15*time.Second, args...)
		return strings.TrimSpace(out), err
	}
	origin, err := git("config", "--local", "--get", "remote.origin.url")
	if err != nil || origin != remote {
		return "", false
	}
	branch, err := git("symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", false
	}
	if _, err := runRelayRemote(ks, teamDir, dir, remote, user, alert, 30*time.Second, []string{"fetch", "--prune", "--no-tags"}, "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return "", false
	}
	refs, err := git("for-each-ref", "--format=%(refname:strip=3)", "refs/remotes/origin/")
	if err != nil {
		return "", false
	}
	var heads []string
	for _, name := range strings.Fields(refs) {
		if name != "HEAD" {
			heads = append(heads, name)
		}
	}
	if len(heads) == 0 {
		return branch, true
	}
	if len(heads) == 1 {
		branch = heads[0]
	}
	target := "refs/remotes/origin/" + branch
	args := []string{"-c", "user.name=FED-LITE-Mesh", "-c", "user.email=mesh@local", "-c", "credential.helper=", "merge", "--no-edit", "-X", "theirs"}
	if _, err = git(append(args, target)...); err == nil {
		return branch, true
	}
	// Independently initialized empty clones can have unrelated roots.
	// Never retry a conflict or combine arbitrary repository histories.
	if _, err := git("merge-base", "HEAD", target); err == nil {
		return "", false
	}
	roots, err := git("log", "--max-parents=0", "--format=%H", "HEAD")
	if err != nil || len(strings.Fields(roots)) != 1 {
		return "", false
	}
	files, err := git("ls-tree", "-r", "--name-only", roots)
	if err != nil || files != ".gitignore" {
		return "", false
	}
	initial, err := git("show", roots+":.gitignore")
	if err != nil || initial != "*.processed" {
		return "", false
	}
	_, err = git(append(args, "--allow-unrelated-histories", target)...)
	return branch, err == nil
}

func syncRelayRepoLocked(paths *config.Paths, ks *config.Keystore, teamDir string, onAlert func(string)) bool {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	relayURL, user := RelayRemote(paths, ks, teamDir)
	if relayURL == "" || !hasRelayToken(ks, teamDir, relayURL) {
		return false
	}
	relayDir := RelayLocalDir(paths, teamDir)
	gitDir := filepath.Join(relayDir, ".git")
	// A URL edit must never publish the previous relay's history to the
	// new destination. Retain the old checkout in case it has unsent work.
	if _, err := os.Stat(gitDir); err == nil {
		origin, err := runRelayGit(relayDir, nil, 10*time.Second, "config", "--local", "--get", "remote.origin.url")
		if err != nil {
			return false
		}
		if strings.TrimSpace(origin) != relayURL {
			backup, err := os.MkdirTemp(filepath.Dir(relayDir), ".previous-relay-")
			if err != nil || os.Rename(relayDir, filepath.Join(backup, "checkout")) != nil {
				return false
			}
		}
	}
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		_ = os.RemoveAll(relayDir)
		if err := os.MkdirAll(relayDir, 0o755); err != nil {
			return false
		}
		if _, cErr := runRelayRemote(ks, teamDir, "", relayURL, user, onAlert, 45*time.Second, []string{"clone"}, relayDir); cErr != nil {
			return false
		}
		if _, err := runRelayGit(relayDir, nil, 10*time.Second, "remote", "set-url", "origin", relayURL); err != nil {
			return false
		}
		if _, err := runRelayGit(relayDir, nil, 10*time.Second, "config", "user.name", "FED-LITE-Mesh"); err != nil {
			return false
		}
		if _, err := runRelayGit(relayDir, nil, 10*time.Second, "config", "user.email", "mesh@local"); err != nil {
			return false
		}
		// Clone may succeed without checking out anything if the server's
		// default branch is missing. Resolve the published branch now.
		if _, err := runRelayGit(relayDir, nil, 10*time.Second, "rev-parse", "--verify", "HEAD"); err != nil {
			if _, ok := refreshRelay(ks, teamDir, relayDir, relayURL, user, onAlert); !ok {
				return false
			}
		}
	} else {
		if _, err := runRelayGit(relayDir, nil, 10*time.Second, "add", "-A"); err != nil {
			return false
		}
		if st, err := runRelayGit(relayDir, nil, 10*time.Second, "status", "--porcelain"); err != nil {
			return false
		} else if strings.TrimSpace(st) != "" {
			if err := gitrepo.CommitTeamState(context.Background(), relayDir, ks, "FED-LITE-Mesh", "Local relay state commit"); err != nil {
				return false
			}
		}
		if _, ok := refreshRelay(ks, teamDir, relayDir, relayURL, user, onAlert); !ok {
			return false
		}
	}

	giPath := filepath.Join(relayDir, ".gitignore")
	giData, _ := os.ReadFile(giPath)
	if !strings.Contains(string(giData), "*.processed") {
		f, err := os.OpenFile(giPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			_, _ = f.WriteString("\n*.processed\n")
			_ = f.Close()
			_, _ = runRelayGit(relayDir, nil, 10*time.Second, "add", ".gitignore")
			_, _ = runRelayGit(relayDir, nil, 10*time.Second, "-c", "user.name=FED-LITE-Mesh", "-c", "user.email=mesh@local", "commit", "-m", "Ignore processed message files")
		}
	}
	return true
}

func pushRelayRepoLocked(paths *config.Paths, ks *config.Keystore, teamDir string, onAlert func(string)) bool {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	relayURL, user := RelayRemote(paths, ks, teamDir)
	relayDir := RelayLocalDir(paths, teamDir)
	if relayURL == "" || !hasRelayToken(ks, teamDir, relayURL) {
		return false
	}
	if _, err := os.Stat(relayDir); os.IsNotExist(err) {
		return false
	}
	branch, ok := refreshRelay(ks, teamDir, relayDir, relayURL, user, onAlert)
	if !ok {
		return false
	}
	if _, err := runRelayGit(relayDir, nil, 15*time.Second, "add", "."); err != nil {
		return false
	}
	if st, err := runRelayGit(relayDir, nil, 10*time.Second, "status", "--porcelain"); err != nil {
		return false
	} else if strings.TrimSpace(st) != "" {
		if err := gitrepo.CommitTeamState(context.Background(), relayDir, ks, "FED-LITE-Mesh", "Mesh State Update"); err != nil {
			return false
		}
	}
	head, err := runRelayGit(relayDir, nil, 10*time.Second, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false
	}
	head = strings.TrimSpace(head)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if err := gitrepo.CheckPush(ctx, relayDir, head, ks); err != nil {
		if onAlert != nil {
			onAlert(err.Error())
		}
		return false
	}
	_, err = runRelayRemote(ks, teamDir, relayDir, relayURL, user, onAlert, 30*time.Second, []string{"push", "--no-follow-tags", "--recurse-submodules=no"}, head+":refs/heads/"+branch)
	return err == nil
}

func PublishTeamManifest(paths *config.Paths, ks *config.Keystore, myTeam, readmeContent, teamDir, oldTeamName string, onAlert func(string)) bool {
	relayMu.Lock()
	defer relayMu.Unlock()

	if !syncRelayRepoLocked(paths, ks, teamDir, onAlert) {
		return false
	}
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	if myTeam == "" {
		myTeam = paths.TeamName()
	}
	secrets, err := ks.ManagedSecretFilter(teamDir)
	if err != nil || secrets.Contains(myTeam) {
		return false
	}
	readmeContent = secrets.Redact(readmeContent)
	relayDir := RelayLocalDir(paths, teamDir)

	stale := map[string]bool{}
	if oldTeamName != "" && !strings.EqualFold(oldTeamName, myTeam) {
		stale[oldTeamName] = true
	}
	for sName := range stale {
		for _, sub := range []string{"teams", "messages"} {
			sp := filepath.Join(relayDir, sub, sName)
			if _, err := os.Stat(sp); err == nil {
				_ = os.RemoveAll(sp)
				_, _ = runRelayGit(relayDir, nil, 10*time.Second, "rm", "-rf", sub+"/"+sName)
			}
		}
	}

	relayTeamDir := filepath.Join(relayDir, "teams", myTeam)
	if err := os.MkdirAll(relayTeamDir, 0755); err != nil {
		return false
	}
	if err := os.WriteFile(filepath.Join(relayTeamDir, "README.md"), []byte(readmeContent), 0644); err != nil {
		return false
	}

	seed, err := GetOrCreateSeed(paths, ks, teamDir)
	if err != nil {
		return false
	}
	_, _, pubPEM, err := DeriveSigningKey(seed)
	if err != nil {
		return false
	}
	manifest := map[string]any{
		"team_name":  myTeam,
		"pubkey":     pubPEM,
		"updated_at": float64(time.Now().Unix()),
	}
	b, _ := json.MarshalIndent(manifest, "", "    ")
	if err := os.WriteFile(filepath.Join(relayTeamDir, "identity.json"), b, 0644); err != nil {
		return false
	}
	return pushRelayRepoLocked(paths, ks, teamDir, onAlert)
}

func UnpublishTeam(paths *config.Paths, ks *config.Keystore, teamName, teamDir string, onAlert func(string)) bool {
	relayMu.Lock()
	defer relayMu.Unlock()
	if !syncRelayRepoLocked(paths, ks, teamDir, onAlert) {
		return false
	}
	relayDir := RelayLocalDir(paths, teamDir)
	removed := false
	for _, sub := range []string{"teams", "messages"} {
		p := filepath.Join(relayDir, sub, teamName)
		if _, err := os.Stat(p); err == nil {
			_ = os.RemoveAll(p)
			_, _ = runRelayGit(relayDir, nil, 10*time.Second, "rm", "-rf", sub+"/"+teamName)
			removed = true
		}
	}
	if removed {
		return pushRelayRepoLocked(paths, ks, teamDir, onAlert)
	}
	return true
}

func AutoPublishManifest(paths *config.Paths, ks *config.Keystore, teamDir string, onAlert func(string)) bool {
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	readmeBytes, _ := os.ReadFile(filepath.Join(teamDir, "README.md"))
	return PublishTeamManifest(paths, ks, paths.TeamName(), string(readmeBytes), teamDir, "", onAlert)
}

// PeerTeamNames reads the local relay roster without fetching or loading charters.
// os.ReadDir returns names in a stable order for tool schemas.
func PeerTeamNames(paths *config.Paths, teamDir string) []string {
	if url, _ := RelayRemote(paths, nil, teamDir); url == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(RelayLocalDir(paths, teamDir), "teams"))
	if err != nil {
		return nil
	}
	var names []string
	myTeam := paths.TeamName()
	for _, ent := range entries {
		if ent.IsDir() && !strings.EqualFold(ent.Name(), myTeam) {
			names = append(names, ent.Name())
		}
	}
	return names
}

func DiscoverPeerTeams(paths *config.Paths, teamDir string) map[string]string {
	teamsDir := filepath.Join(RelayLocalDir(paths, teamDir), "teams")
	peers := map[string]string{}
	for _, tName := range PeerTeamNames(paths, teamDir) {
		charter := "No charter description provided."
		if raw, err := os.ReadFile(filepath.Join(teamsDir, tName, "README.md")); err == nil {
			if s := strings.TrimSpace(string(raw)); s != "" {
				charter = s
			}
		}
		peers[tName] = charter
	}
	return peers
}

func getPeerTeamPubkey(paths *config.Paths, teamName, teamDir string) (ed25519.PublicKey, error) {
	relayDir := RelayLocalDir(paths, teamDir)
	idPath := filepath.Join(relayDir, "teams", teamName, "identity.json")
	raw, err := os.ReadFile(idPath)
	if err != nil {
		return nil, fmt.Errorf("sender team '%s' is not registered in the channel relay", teamName)
	}
	var doc struct {
		Pubkey string `json:"pubkey"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Pubkey == "" {
		return nil, fmt.Errorf("no public key registered for team '%s'", teamName)
	}
	blk, _ := pem.Decode([]byte(doc.Pubkey))
	if blk == nil {
		return nil, fmt.Errorf("invalid PEM public key for team '%s'", teamName)
	}
	parsed, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("public key for team '%s' is not Ed25519", teamName)
	}
	return pub, nil
}

type BundleManifest struct {
	senderKey      ed25519.PublicKey
	MsgID          string  `json:"msg_id"`
	Timestamp      float64 `json:"timestamp"`
	FromTeam       string  `json:"from_team"`
	TargetTeam     string  `json:"target_team"`
	Instruction    string  `json:"instruction"`
	HasAttachments bool    `json:"has_attachments"`
}

type bundleHeader struct {
	Version    string `json:"version"`
	MsgID      string `json:"msg_id"`
	FromTeam   string `json:"from_team"`
	TargetTeam string `json:"target_team"`
	Nonce      string `json:"nonce"`
	Tag        string `json:"tag"`
	Ephemeral  string `json:"ephemeral"`
	Pubkey     string `json:"pubkey"`
}

func PackageAndEncrypt(paths *config.Paths, ks *config.Keystore, instruction string, attachments []string, targetTeam, fromTeam, teamDir string) ([]byte, string, error) {
	secrets, err := ks.ManagedSecretFilter(teamDir)
	if err != nil {
		return nil, "", err
	}
	if secrets.Contains(fromTeam) || secrets.Contains(targetTeam) {
		return nil, "", errors.New(i18n.T("secrets_dispatch_identity", "A team name contains a registered secret and cannot be used for dispatch."))
	}
	instruction = secrets.Redact(instruction)
	seed, err := GetOrCreateSeed(paths, ks, teamDir)
	if err != nil {
		return nil, "", err
	}
	_, signPriv, pubPEM, err := DeriveSigningKey(seed)
	if err != nil {
		return nil, "", err
	}

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	usedNames := map[string]bool{}
	hasFiles := false
	remaining := int64(dispatchBytes)
	for _, f := range attachments {
		if strings.TrimSpace(f) == "" {
			continue
		}
		target := f
		if !filepath.IsAbs(target) {
			target = filepath.Join(paths.WorkspaceDir(), f)
		}
		relative, e := filepath.Rel(paths.WorkspaceDir(), target)
		if e != nil || !filepath.IsLocal(relative) {
			return nil, "", os.ErrPermission
		}
		input, e := os.OpenInRoot(paths.WorkspaceDir(), relative)
		if e != nil {
			continue
		}
		info, statErr := input.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			input.Close()
			continue
		}
		if info.Size() > remaining || len(usedNames) >= dispatchEntries {
			input.Close()
			return nil, "", errors.New(i18n.T("mesh_attachment_limit", "dispatch attachment limit exceeded"))
		}
		rawFile, rErr := io.ReadAll(io.LimitReader(input, remaining+1))
		input.Close()
		if rErr != nil {
			continue
		}
		arc := filepath.Base(target)
		if rel, rErr := filepath.Rel(paths.WorkspaceDir(), target); rErr == nil && !strings.HasPrefix(rel, "..") {
			arc = filepath.ToSlash(rel)
		}
		if secrets.Contains(arc) {
			arc = "attachment" + secrets.Redact(filepath.Ext(arc))
		}
		if secrets.Contains(arc) {
			return nil, "", errors.New(i18n.T("workspace_git_secret", "Git stopped because a saved secret could not be removed safely."))
		}
		baseArc := arc
		idx := 1
		for usedNames[arc] {
			ext := filepath.Ext(baseArc)
			arc = fmt.Sprintf("%s_%d%s", strings.TrimSuffix(baseArc, ext), idx, ext)
			idx++
		}
		usedNames[arc] = true
		w, wErr := zw.Create(arc)
		if wErr != nil {
			continue
		}

		rawFile, rErr = secrets.RedactFile(rawFile, filepath.Ext(target) == ".json")
		if rErr != nil {
			return nil, "", rErr
		}
		remaining -= int64(len(rawFile))
		if remaining < 0 {
			return nil, "", errors.New(i18n.T("mesh_attachment_limit", "dispatch attachment limit exceeded"))
		}
		if _, wErr := w.Write(rawFile); wErr != nil {
			return nil, "", wErr
		}
		hasFiles = true
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	rawZip := zipBuf.Bytes()
	if !hasFiles {
		rawZip = nil
	}

	msgID := fmt.Sprintf("msg_%d", time.Now().UnixMilli())
	manifest := BundleManifest{
		MsgID:          msgID,
		Timestamp:      float64(time.Now().UnixNano()) / 1e9,
		FromTeam:       fromTeam,
		TargetTeam:     targetTeam,
		Instruction:    instruction,
		HasAttachments: hasFiles,
	}
	manifestBytes, _ := json.Marshal(manifest)

	ephemeral := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, ephemeral); err != nil {
		return nil, "", err
	}
	ikm := append([]byte(seed), ephemeral...)
	sessionKey := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, []byte("session-salt"), nil), sessionKey); err != nil {
		return nil, "", err
	}

	var payload bytes.Buffer
	payload.Write(manifestBytes)
	payload.WriteString("\n---ZIP---\n")
	payload.Write(rawZip)

	aead, err := chacha20poly1305.New(sessionKey)
	if err != nil {
		return nil, "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, "", err
	}
	sealed := aead.Seal(nil, nonce, payload.Bytes(), nil)
	tagSize := aead.Overhead()
	ciphertext := sealed[:len(sealed)-tagSize]
	tag := sealed[len(sealed)-tagSize:]

	hdr := bundleHeader{
		Version:    "1.0",
		MsgID:      msgID,
		FromTeam:   fromTeam,
		TargetTeam: targetTeam,
		Nonce:      hex.EncodeToString(nonce),
		Tag:        hex.EncodeToString(tag),
		Ephemeral:  hex.EncodeToString(ephemeral),
		Pubkey:     pubPEM,
	}
	hdrBytes, _ := json.Marshal(hdr)
	sig := ed25519.Sign(signPriv, append(append([]byte(nil), hdrBytes...), ciphertext...))

	var out bytes.Buffer
	out.Write(hdrBytes)
	out.WriteString("\n---SIG---\n")
	out.Write(sig)
	out.WriteString("\n---DATA---\n")
	out.Write(ciphertext)
	return out.Bytes(), msgID, nil
}

func UnpackAndDecrypt(paths *config.Paths, ks *config.Keystore, rawBundle []byte, stageDir, teamDir string) (BundleManifest, []string, error) {
	seed, err := GetOrCreateSeed(paths, ks, teamDir)
	if err != nil {
		return BundleManifest{}, nil, err
	}
	parts := bytes.SplitN(rawBundle, []byte("\n---SIG---\n"), 2)
	if len(parts) != 2 {
		return BundleManifest{}, nil, errors.New("malformed fedmsg bundle (missing SIG)")
	}
	hdrBytes := parts[0]
	sigAndData := bytes.SplitN(parts[1], []byte("\n---DATA---\n"), 2)
	if len(sigAndData) != 2 {
		return BundleManifest{}, nil, errors.New("malformed fedmsg bundle (missing DATA)")
	}
	sig := sigAndData[0]
	ciphertext := sigAndData[1]

	var hdr bundleHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return BundleManifest{}, nil, err
	}
	if !dispatchSegment(hdr.FromTeam) || !dispatchSegment(hdr.MsgID) || !dispatchSegment(hdr.TargetTeam) || hdr.TargetTeam != paths.TeamName() {
		return BundleManifest{}, nil, errors.New(i18n.T("mesh_address_invalid", "invalid dispatch address or recipient"))
	}
	pub, err := getPeerTeamPubkey(paths, hdr.FromTeam, teamDir)
	if err != nil {
		return BundleManifest{}, nil, err
	}
	if !ed25519.Verify(pub, append(append([]byte(nil), hdrBytes...), ciphertext...), sig) {
		return BundleManifest{}, nil, errors.New("Ed25519 signature verification failed")
	}

	ephemeral, err := hex.DecodeString(hdr.Ephemeral)
	if err != nil {
		return BundleManifest{}, nil, err
	}
	nonce, err := hex.DecodeString(hdr.Nonce)
	if err != nil {
		return BundleManifest{}, nil, err
	}
	tag, err := hex.DecodeString(hdr.Tag)
	if err != nil {
		return BundleManifest{}, nil, err
	}

	ikm := append([]byte(seed), ephemeral...)
	sessionKey := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, []byte("session-salt"), nil), sessionKey); err != nil {
		return BundleManifest{}, nil, err
	}

	aead, err := chacha20poly1305.New(sessionKey)
	if err != nil {
		return BundleManifest{}, nil, err
	}
	if len(nonce) != aead.NonceSize() || len(tag) != aead.Overhead() {
		return BundleManifest{}, nil, errors.New(i18n.T("mesh_invalid_envelope", "invalid dispatch envelope"))
	}
	combined := append(append([]byte(nil), ciphertext...), tag...)
	decrypted, err := aead.Open(nil, nonce, combined, nil)
	if err != nil {
		return BundleManifest{}, nil, fmt.Errorf("decryption failed (check channel PSK): %w", err)
	}

	decParts := bytes.SplitN(decrypted, []byte("\n---ZIP---\n"), 2)
	if len(decParts) != 2 {
		return BundleManifest{}, nil, errors.New("malformed decrypted payload")
	}
	var manifest BundleManifest
	if err := json.Unmarshal(decParts[0], &manifest); err != nil {
		return BundleManifest{}, nil, err
	}
	if manifest.FromTeam != hdr.FromTeam || manifest.TargetTeam != hdr.TargetTeam || manifest.MsgID != hdr.MsgID {
		return BundleManifest{}, nil, errors.New(i18n.T("mesh_manifest_mismatch", "dispatch manifest does not match the signed header"))
	}
	manifest.senderKey = pub

	if len(decParts[1]) == 0 {
		return manifest, nil, nil
	}
	files, err := extractDispatch(stageDir, manifest.MsgID, decParts[1])
	if err != nil {
		return BundleManifest{}, nil, err
	}
	return manifest, files, nil
}

func dispatchSegment(s string) bool {
	return filepath.IsLocal(s) && s != "." && !strings.ContainsAny(s, "/\\:\x00")
}

const dispatchBytes = 256 << 20
const dispatchEntries = 4096

func extractDispatch(stage, id string, data []byte) ([]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > dispatchEntries {
		return nil, errors.New(i18n.T("mesh_entry_limit", "too many dispatch entries"))
	}
	var remaining uint64 = dispatchBytes
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") || !filepath.IsLocal(filepath.FromSlash(name)) || f.UncompressedSize64 > remaining {
			return nil, errors.New(i18n.T("mesh_invalid_attachment", "invalid or oversized dispatch attachment"))
		}
		remaining -= f.UncompressedSize64
	}
	if err := os.MkdirAll(stage, 0700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(stage, ".dispatch-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dest, err := filepath.Abs(filepath.Join(stage, id))
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range zr.File {
		name := filepath.FromSlash(f.Name)
		if f.FileInfo().IsDir() {
			continue
		}
		if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return nil, err
		}
		input, err := f.Open()
		if err != nil {
			return nil, err
		}
		output, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			input.Close()
			return nil, err
		}
		n, err := io.Copy(output, io.LimitReader(input, int64(f.UncompressedSize64)+1))
		if err = errors.Join(err, output.Close(), input.Close()); err != nil {
			return nil, err
		}
		if uint64(n) != f.UncompressedSize64 {
			return nil, zip.ErrFormat
		}
		files = append(files, filepath.Join(dest, name))
	}
	if err := os.Rename(tmp, dest); err != nil {
		return nil, err
	}
	return files, nil
}

func SendDispatch(paths *config.Paths, ks *config.Keystore, targetTeam, instruction string, attachments []string, teamDir string, onAlert func(string)) string {
	return sendDispatch(paths, ks, targetTeam, instruction, attachments, teamDir, "", nil, onAlert)
}

// ScheduledDispatchFingerprint identifies the relay and the recipient key
// shown when the user approves a fixed scheduled message.
func ScheduledDispatchFingerprint(paths *config.Paths, target string) (string, error) {
	for _, team := range PeerTeamNames(paths, "") {
		if !strings.EqualFold(team, strings.TrimSpace(target)) {
			continue
		}
		key, err := getPeerTeamPubkey(paths, team, "")
		if err != nil {
			return "", err
		}
		return dispatchPeerFingerprint(paths, "", team, key), nil
	}
	return "", errors.New(i18n.T("schedule_dispatch_recipient", "Select a registered recipient team to approve this dispatch."))
}

func dispatchPeerFingerprint(paths *config.Paths, teamDir, team string, key ed25519.PublicKey) string {
	relay, _ := RelayRemote(paths, nil, teamDir)
	identity, _ := json.Marshal([]any{relay, team, []byte(key)})
	return fmt.Sprintf("%x", sha256.Sum256(identity))
}

func SendScheduledDispatch(paths *config.Paths, ks *config.Keystore, targetTeam, instruction, fingerprint string, authorized func() bool) string {
	if fingerprint == "" || authorized == nil || !authorized() {
		return i18n.T("schedule_external_changed", "The approved tool changed. Open the schedule and approve it again.")
	}
	return sendDispatch(paths, ks, targetTeam, instruction, nil, "", fingerprint, authorized, nil)
}

func sendDispatch(paths *config.Paths, ks *config.Keystore, targetTeam, instruction string, attachments []string, teamDir, fingerprint string, authorized func() bool, onAlert func(string)) string {
	relayMu.Lock()
	defer relayMu.Unlock()

	if !syncRelayRepoLocked(paths, ks, teamDir, onAlert) {
		return "Error: Could not sync with relay repo. Check Relay URL/PAT via /team relay."
	}
	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	fromTeam := paths.TeamName()
	relayDir := RelayLocalDir(paths, teamDir)
	teamsDir := filepath.Join(relayDir, "teams")

	entries, _ := os.ReadDir(teamsDir)
	var validTeams []string
	matched := ""
	for _, ent := range entries {
		if ent.IsDir() {
			validTeams = append(validTeams, ent.Name())
			if strings.EqualFold(ent.Name(), strings.TrimSpace(targetTeam)) {
				matched = ent.Name()
			}
		}
	}
	if matched == "" {
		var peers []string
		for _, vt := range validTeams {
			if !strings.EqualFold(vt, fromTeam) {
				peers = append(peers, "'"+vt+"'")
			}
		}
		pStr := "None"
		if len(peers) > 0 {
			pStr = strings.Join(peers, ", ")
		}
		return fmt.Sprintf("Error: No such team '%s'. Registered peers on this channel: [%s]. Dispatch rejected.", targetTeam, pStr)
	}
	if strings.EqualFold(matched, fromTeam) {
		return fmt.Sprintf("Error: Cannot dispatch message to your own team ('%s').", fromTeam)
	}
	if fingerprint != "" {
		current, err := ScheduledDispatchFingerprint(paths, matched)
		if err != nil || fingerprint != current || !authorized() {
			return i18n.T("schedule_external_changed", "The approved tool changed. Open the schedule and approve it again.")
		}
	}

	bundle, msgID, err := PackageAndEncrypt(paths, ks, instruction, attachments, matched, fromTeam, teamDir)
	if err != nil {
		return fmt.Sprintf("Error packaging dispatch: %v", err)
	}

	inbox := filepath.Join(relayDir, "messages", matched)
	_ = os.MkdirAll(inbox, 0o755)
	_ = os.WriteFile(filepath.Join(inbox, msgID+".fedmsg"), bundle, 0o644)
	metaBytes, _ := json.Marshal(map[string]any{
		"msg_id":      msgID,
		"from_team":   fromTeam,
		"target_team": matched,
		"ticks":       1,
		"created":     float64(time.Now().Unix()),
	})
	_ = os.WriteFile(filepath.Join(inbox, msgID+".meta.json"), metaBytes, 0o644)

	if !pushRelayRepoLocked(paths, ks, teamDir, onAlert) {
		return "Error: Failed to push dispatch package to relay repo."
	}
	return fmt.Sprintf("[Single Tick] Dispatch package '%s' stored in relay inbox for team '%s'.", msgID, matched)
}

func EmitACK(paths *config.Paths, ks *config.Keystore, msgID, forTeam, status, teamDir string, onAlert func(string)) {
	relayMu.Lock()
	defer relayMu.Unlock()
	relayDir := RelayLocalDir(paths, teamDir)
	acksDir := filepath.Join(relayDir, "acks")
	_ = os.MkdirAll(acksDir, 0o755)
	b, _ := json.Marshal(map[string]any{
		"msg_id":   msgID,
		"for_team": forTeam,
		"status":   status,
		"time":     float64(time.Now().Unix()),
	})
	_ = os.WriteFile(filepath.Join(acksDir, "ack_"+msgID+".json"), b, 0o644)
	_ = pushRelayRepoLocked(paths, ks, teamDir, onAlert)
}

func processACKsAndPurgeLocked(paths *config.Paths, ks *config.Keystore, teamDir string, onAlert func(string)) {
	relayDir := RelayLocalDir(paths, teamDir)
	if _, err := os.Stat(relayDir); os.IsNotExist(err) {
		return
	}
	acksDir := filepath.Join(relayDir, "acks")
	entries, err := os.ReadDir(acksDir)
	if err != nil {
		return
	}
	purgedAny := false
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasPrefix(name, "ack_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(acksDir, name))
		if err != nil {
			continue
		}
		var ack struct {
			MsgID  string `json:"msg_id"`
			Status string `json:"status"`
		}
		if json.Unmarshal(raw, &ack) != nil || !dispatchSegment(ack.MsgID) || ack.Status != "triple_tick" {
			continue
		}
		msgsRoot := filepath.Join(relayDir, "messages")
		teamSubs, _ := os.ReadDir(msgsRoot)
		for _, sub := range teamSubs {
			if !sub.IsDir() {
				continue
			}
			pkg := filepath.Join(msgsRoot, sub.Name(), ack.MsgID+".fedmsg")
			proc := pkg + ".processed"
			meta := filepath.Join(msgsRoot, sub.Name(), ack.MsgID+".meta.json")
			for _, cand := range []string{pkg, proc} {
				if _, err := os.Stat(cand); err == nil {
					_ = os.Remove(cand)
					_, _ = runRelayGit(relayDir, nil, 15*time.Second, "add", "-A")
					_, _ = runRelayGit(relayDir, nil, 15*time.Second, "commit", "-m", "Purge acknowledged message "+ack.MsgID)
					purgedAny = true
				}
			}
			if rawM, err := os.ReadFile(meta); err == nil {
				var mDoc map[string]any
				if json.Unmarshal(rawM, &mDoc) == nil && mDoc["status"] == "purged" {
					continue
				}
				b, _ := json.Marshal(map[string]any{"msg_id": ack.MsgID, "ticks": 3, "status": "purged"})
				_ = os.WriteFile(meta, b, 0o644)
			}
		}
	}
	if purgedAny {
		_ = pushRelayRepoLocked(paths, ks, teamDir, onAlert)
	}
}

type IncomingDispatch struct {
	SenderFingerprint string
	MsgID             string
	SenderTeam        string
	Instruction       string
	Attachments       []string
	Remaining         int
}

func PollInbox(paths *config.Paths, ks *config.Keystore, teamDir string, onAlert func(string)) (*IncomingDispatch, error) {
	relayMu.Lock()
	if !syncRelayRepoLocked(paths, ks, teamDir, onAlert) {
		relayMu.Unlock()
		return nil, nil
	}
	processACKsAndPurgeLocked(paths, ks, teamDir, onAlert)
	relayMu.Unlock()

	if teamDir == "" {
		teamDir = paths.TeamDir()
	}
	myTeam := paths.TeamName()
	relayDir := RelayLocalDir(paths, teamDir)
	if !dispatchSegment(myTeam) {
		return nil, errors.New(i18n.T("mesh_invalid_inbox", "invalid inbox name"))
	}
	relay, err := os.OpenRoot(relayDir)
	if err != nil {
		return nil, err
	}
	defer relay.Close()
	inbox, err := relay.OpenRoot(filepath.Join("messages", myTeam))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer inbox.Close()
	entries, err := fs.ReadDir(inbox.FS(), ".")
	if err != nil {
		return nil, nil
	}
	var fedmsgs []string
	for _, ent := range entries {
		if ent.Type().IsRegular() && strings.HasSuffix(ent.Name(), ".fedmsg") {
			fedmsgs = append(fedmsgs, ent.Name())
		}
	}
	if len(fedmsgs) == 0 {
		return nil, nil
	}

	fpath := fedmsgs[0]
	procPath := fpath + ".processed"
	if err := inbox.Rename(fpath, procPath); err != nil {
		return nil, err
	}
	raw, err := inbox.ReadFile(procPath)
	if err != nil {
		return nil, err
	}
	stageDir := filepath.Join(teamDir, ".inbox_artifacts")
	manifest, extracted, err := UnpackAndDecrypt(paths, ks, raw, stageDir, teamDir)
	if err != nil {
		return nil, err
	}

	// Keep receipts outside the relay so a relay reset cannot replay a
	// verified dispatch under a new filename. Only the first claimant runs it.
	if err := recordDispatch(teamDir, manifest); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, nil
		}
		return nil, err
	}
	EmitACK(paths, ks, manifest.MsgID, manifest.FromTeam, "triple_tick", teamDir, onAlert)

	return &IncomingDispatch{
		SenderFingerprint: dispatchPeerFingerprint(paths, teamDir, manifest.FromTeam, manifest.senderKey),
		MsgID:             manifest.MsgID,
		SenderTeam:        manifest.FromTeam,
		Instruction:       manifest.Instruction,
		Attachments:       extracted,
		Remaining:         len(fedmsgs) - 1,
	}, nil
}

func recordDispatch(teamDir string, manifest BundleManifest) error {
	dir := filepath.Join(config.SysDir(), "mesh_receipts", config.TeamTagForDir(teamDir))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	id, _ := json.Marshal([]any{manifest.FromTeam, manifest.TargetTeam, manifest.MsgID})
	file, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256(id))), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return file.Close()
}

// ConfigureRelay binds credentials to the selected team before publishing.
// Blank PATs may only reuse a token for the same configured HTTPS remote.
func ConfigureRelay(paths *config.Paths, ks *config.Keystore, remote, user string, pat, psk []byte) error {
	defer clear(pat)
	defer clear(psk)
	target, err := gitauth.ValidateRemoteURL(remote)
	if err != nil {
		return err
	}
	if ks == nil || ks.NeedsUnlock() {
		return config.ErrKeystoreLocked
	}
	relayMu.Lock()
	defer relayMu.Unlock()
	dir := paths.TeamDir()
	if len(bytes.TrimSpace(pat)) == 0 {
		if existing, _ := RelayRemote(paths, ks, dir); existing == target {
			pat = relayToken(ks, dir, target)
			defer clear(pat)
		}
		if len(bytes.TrimSpace(pat)) == 0 {
			return errors.New(i18n.T("relay_pat_required", "Enter a PAT for this relay repository."))
		}
	}
	if err := SaveRelayRemote(paths, ks, target, user, pat, dir); err != nil {
		return err
	}
	if seed := bytes.TrimSpace(psk); len(seed) > 0 {
		return ks.SetSecret("mesh_seed_"+config.TeamTagForDir(dir), seed)
	}
	_, err = GetOrCreateSeed(paths, ks, dir)
	return err
}
