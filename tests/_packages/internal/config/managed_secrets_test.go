package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedSecretsRedactNestedJSONAcrossTeamsAndPurge(t *testing.T) {
	k := NewKeystore(nil, false)
	k.fallbackPath = filepath.Join(t.TempDir(), "keystore.enc.json")
	if err := k.Unlock("test-passphrase"); err != nil {
		t.Fatal(err)
	}
	if err := k.UpdateManagedSecret("team", "sample", []byte("ab")); err == nil {
		t.Fatal("short secret accepted")
	}
	first, second := "prefix-X\t\"secret\"", "another-secret-value"
	for _, record := range [][3]string{{"alpha", "service", first}, {"beta", "worker", second}} {
		if err := k.UpdateManagedSecret(record[0], record[1], []byte(record[2])); err != nil {
			t.Fatal(err)
		}
	}
	filter, err := k.ManagedSecretFilter("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if got := filter.Expand("x=%service%, y=%worker%"); got != "x="+first+", y=%worker%" {
		t.Fatal("mnemonic expansion crossed team scope")
	}
	args, _ := json.Marshal(map[string]string{"nested": first})
	wire, _ := json.Marshal(map[string]any{
		"messages": []map[string]string{{"content": "prompt " + second}, {"arguments": string(args)}, {"content": "result " + first}},
	})
	clean, err := filter.RedactJSON(wire)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(clean), "another-secret") || strings.Contains(string(clean), "prefix-X") ||
		!strings.Contains(string(clean), "%service%") || !strings.Contains(string(clean), "[redacted]") {
		t.Fatal("payload still includes secret data or lacks redaction markers")
	}
	names, err := k.ManagedSecretNames("alpha")
	if err != nil || len(names) != 1 || names[0] != "service" {
		t.Fatal("unexpected public list")
	}
	disk, err := os.ReadFile(k.fallbackPath)
	if err != nil || strings.Contains(string(disk), second) || strings.Contains(string(disk), "prefix-X") {
		t.Fatal("managed secrets were not stored encrypted")
	}
	locked := NewKeystore(nil, false)
	locked.fallbackPath = k.fallbackPath
	if _, err := locked.ManagedSecretFilter("alpha"); err == nil {
		t.Fatal("locked keyring allowed unfiltered outbound data")
	}
	if err := k.PurgeManagedSecrets("alpha"); err != nil {
		t.Fatal(err)
	}
	if names, _ := k.ManagedSecretNames("alpha"); len(names) != 0 {
		t.Fatal("team purge retained an entry")
	}
	if names, _ := k.ManagedSecretNames("beta"); len(names) != 1 {
		t.Fatal("team purge touched another team")
	}
	if err := k.UpdateManagedSecret("beta", "worker", nil); err != nil {
		t.Fatal(err)
	}
	registry, err := k.loadManagedSecrets()
	if err != nil || len(registry) != 0 {
		t.Fatal("last deletion did not remove registry values")
	}
}

func TestSecretRedactionHoldsPartialStreamAndKeepsJSONValid(t *testing.T) {
	k := NewKeystore(nil, false)
	k.fallbackPath = filepath.Join(t.TempDir(), "keystore.enc.json")
	if err := k.Unlock("fixture passphrase"); err != nil {
		t.Fatal(err)
	}
	if err := k.UpdateManagedSecret("team", "token", []byte("private-token")); err != nil {
		t.Fatal(err)
	}
	filter, err := k.ManagedSecretFilter("team")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ in, want string }{
		{"answer private", "answer "},
		{"answer private-token", "answer %token%"},
		{"answer private-told", "answer private-told"},
	} {
		if got := filter.RedactStream(tc.in, false); got != tc.want {
			t.Fatalf("stream snapshot: %q, want %q", got, tc.want)
		}
	}
	clean, err := filter.RedactFile([]byte(`{"input":"\u0070rivate-token"}`), true)
	if err != nil || string(clean) != `{"input":"%token%"}` {
		t.Fatalf("JSON fixture was not cleaned: %q, %v", clean, err)
	}
}
