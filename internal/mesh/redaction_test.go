package mesh

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/config"
)

func TestDispatchRedactsInstructionsAndAttachmentBeforeEncryption(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	paths := config.NewPaths("")
	keys := config.NewKeystore(paths, false)
	if err := keys.Unlock("fixture passphrase"); err != nil {
		t.Fatal(err)
	}
	team := paths.TeamDir()
	const secret = "dispatch-fixture-private-value"
	if err := keys.UpdateManagedSecret(team, "token", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	seed, err := GetOrCreateSeed(paths, keys, team)
	if err != nil {
		t.Fatal(err)
	}
	_, _, public, err := DeriveSigningKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(RelayLocalDir(paths, team), "teams", "Sender", "identity.json")
	if err := os.MkdirAll(filepath.Dir(identity), 0o755); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]string{"pubkey": public})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(identity, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	attachment := filepath.Join(paths.WorkspaceDir(), secret+".md")
	if err := os.WriteFile(attachment, []byte("attachment "+secret), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle, _, err := PackageAndEncrypt(paths, keys, "instruction "+secret, []string{attachment}, "Recipient", "Sender", team)
	if err != nil {
		t.Fatal(err)
	}
	manifest, files, err := UnpackAndDecrypt(paths, keys, bundle, t.TempDir(), team)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Instruction != "instruction %token%" || len(files) != 1 || strings.Contains(filepath.Base(files[0]), secret) {
		t.Fatalf("dispatch did not scrub the instruction and filename: %+v, %d files", manifest, len(files))
	}
	data, err := os.ReadFile(files[0])
	if err != nil || string(data) != "attachment %token%" {
		t.Fatalf("dispatch attachment was not scrubbed: %v", err)
	}
	data, err = os.ReadFile(attachment)
	if err != nil || string(data) != "attachment "+secret {
		t.Fatalf("local attachment was modified: %v", err)
	}
}
