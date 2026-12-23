package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/mesh"
)

func TestDispatchRoundTripRedactsManagedSecrets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := config.NewPaths(t.TempDir())
	ks := config.NewKeystore(p, false)
	if err := ks.Unlock("test-only"); err != nil {
		t.Fatal(err)
	}
	team := p.TeamDir()
	const secret = "test-dispatch-credential"
	if err := ks.UpdateManagedSecret(team, "dispatch_token", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	seed, err := mesh.GetOrCreateSeed(p, ks, team)
	if err != nil {
		t.Fatal(err)
	}
	_, _, pub, err := mesh.DeriveSigningKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(mesh.RelayLocalDir(p, team), "teams", "Source")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identity, err := json.Marshal(map[string]string{"pubkey": pub})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.json"), identity, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.WorkspaceDir(), "notes.txt"), []byte("Keep this "+secret), 0600); err != nil {
		t.Fatal(err)
	}
	data, id, err := mesh.PackageAndEncrypt(p, ks, "review "+secret, []string{"notes.txt", "notes.txt", "missing.txt"}, "Review", "Source", team)
	if err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if _, _, err := mesh.UnpackAndDecrypt(p, ks, data, stage, team); err == nil {
		t.Fatal("accepted a dispatch for another team")
	}
	settings := p.LoadTeamSettings()
	settings.TeamName = "Review"
	if err := p.SaveTeamSettings(settings); err != nil {
		t.Fatal(err)
	}
	manifest, files, err := mesh.UnpackAndDecrypt(p, ks, data, stage, team)
	if err != nil || manifest.MsgID != id || manifest.FromTeam != "Source" || manifest.TargetTeam != "Review" || manifest.Instruction != "review %dispatch_token%" || !manifest.HasAttachments || len(files) != 2 || files[0] == files[1] {
		t.Fatalf("unexpected dispatch: %+v %v %v", manifest, files, err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil || filepath.Dir(file) != filepath.Join(stage, id) || string(raw) != "Keep this %dispatch_token%" {
			t.Errorf("bad staged file %s: %v", file, err)
		}
	}
	if _, _, err := mesh.PackageAndEncrypt(p, ks, "review", nil, secret, "Source", team); err == nil || strings.Contains(err.Error(), secret) {
		t.Error("secret-bearing identity must be refused privately")
	}
}
