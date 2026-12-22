package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestFallbackKeystoreKeepsEncryptedCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keystore.enc.json")
	k := &Keystore{fallbackPath: path}
	if err := k.Unlock("test passphrase"); err != nil {
		t.Fatal(err)
	}
	token := []byte("fixture-pat-with-\\-\"-unicode")
	if err := k.SetSecret("qa_git_pat", token); err != nil {
		t.Fatal(err)
	}
	cache, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cache, k.fallbackCache) || bytes.Contains(cache, []byte("fixture-pat")) {
		t.Fatal("the cache or file contains plaintext credentials")
	}
	got, err := k.GetSecret("qa_git_pat")
	if err != nil || !bytes.Equal(got, token) {
		t.Fatalf("GetSecret failed: %v", err)
	}
	clear(got)
	next, err := k.GetSecret("qa_git_pat")
	defer clear(next)
	if err != nil || !bytes.Equal(next, token) {
		t.Fatalf("clearing a caller buffer modified the stored value: %v", err)
	}
	if err := k.Unlock("wrong passphrase"); err == nil {
		t.Fatal("invalid passphrase accepted")
	}
	recovered, err := k.GetSecret("qa_git_pat")
	defer clear(recovered)
	if err != nil || !bytes.Equal(recovered, token) {
		t.Fatalf("failed unlock replaced the active key: %v", err)
	}
}

func TestMultilineOSSecretKeepsEveryCredentialSingleLine(t *testing.T) {
	keyring.MockInit()
	keys := &Keystore{}
	key := "test_mcp_config"
	value := "{\r\n  \"mcpServers\": { \"example\": \"" + strings.Repeat("ব\\", 100) + "\" }\n}"
	if err := keys.setOSSecret(key, value); err != nil {
		t.Fatal(err)
	}
	marker, err := keyring.Get(AppServiceName, key)
	chunks := parseKeyringChunks(marker)
	if err != nil || !chunks.encoded || chunks.count < 2 {
		t.Fatalf("multiline config missing chunk record: %v", err)
	}
	for index := range chunks.count {
		stored, err := keyring.Get(AppServiceName, chunks.key(index))
		if err != nil || len(stored) > 256 || strings.ContainsAny(stored, "\r\n") {
			t.Fatalf("unusable credential chunk %d: %v", index, err)
		}
	}
	if roundTrip, err := keys.getOSSecret(key); err != nil || roundTrip != value {
		t.Fatalf("multiline config did not round-trip: %v", err)
	}
	legacy := keyringChunks{id: strings.Repeat("A", 26), count: 1}
	if err := keyring.Set(AppServiceName, legacy.key(0), value); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set(AppServiceName, key, keyringChunkMarker+legacy.id+":1"); err != nil {
		t.Fatal(err)
	}
	if roundTrip, err := keys.getOSSecret(key); err != nil || roundTrip != value {
		t.Fatalf("legacy multiline config was not readable: %v", err)
	}
	if err := keys.setOSSecret(key, value); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(AppServiceName, legacy.key(0)); err != keyring.ErrNotFound {
		t.Fatalf("old credential chunk still present after saving: %v", err)
	}
}
