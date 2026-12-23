package tests

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
	"github.com/zalando/go-keyring"
)

func TestEncryptedKeystorePreferenceOverridesAvailableOSKeychain(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	keyring.MockInit()
	paths := config.NewPaths(dir)
	settings := config.LoadGlobalSettings()
	ks := config.NewKeystore(paths, settings.UseOSKeychain)
	const key = "storage-selection"
	if ks.NeedsUnlock() {
		t.Fatal("expected the mocked OS keychain to be available")
	}
	if err := ks.Set(key, "native credential"); err != nil {
		t.Fatal(err)
	}

	settings.UseOSKeychain = false
	if err := config.SaveGlobalSettings(settings); err != nil {
		t.Fatal(err)
	}
	ks.SetUseOSKeychain(config.LoadGlobalSettings().UseOSKeychain)
	if !ks.NeedsUnlock() {
		t.Fatal("expected the encrypted keystore to require a password")
	}
	if _, err := ks.Get(key); !errors.Is(err, config.ErrKeystoreLocked) {
		t.Fatalf("reading while the encrypted store is locked returned %v", err)
	}
	const password = "test master password"
	const credential = "encrypted credential"
	if err := ks.Unlock(password); err != nil {
		t.Fatal(err)
	}
	if err := ks.Set(key, credential); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(config.SysDir(), "keystore.enc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(credential)) {
		t.Fatal("credential was written as plaintext")
	}
	reopened := config.NewKeystore(paths, config.LoadGlobalSettings().UseOSKeychain)
	if err := reopened.Unlock(password); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Get(key); got != credential || err != nil {
		t.Fatalf("encrypted credential did not round-trip: %v", err)
	}
	reopened.SetUseOSKeychain(true)
	if got, err := reopened.Get(key); got != "native credential" || err != nil {
		t.Fatalf("native credential did not survive backend switching: %v", err)
	}
}

func TestOSKeyringChunksLongCredentials(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	keyring.MockInit()
	ks := config.NewKeystore(config.NewPaths(dir), true)
	const key = "test-credential"
	service := config.AppServiceName

	// Read and replace an existing credential stored as a single keyring entry.
	if err := keyring.Set(service, key, "old value"); err != nil {
		t.Fatal(err)
	}
	if got, err := ks.Get(key); got != "old value" || err != nil {
		t.Fatalf("read existing credential: %v", err)
	}
	value := strings.Repeat("🔑日本語", 650)
	if err := ks.Set(key, value); err != nil {
		t.Fatal(err)
	}
	chunkKeys := osCredentialParts(t, key, value)
	if got, err := ks.Get(key); got != value || err != nil {
		t.Fatalf("read chunked credential: %v", err)
	}
	if err := ks.Set(key, "short replacement"); err != nil {
		t.Fatal(err)
	}
	for _, key := range chunkKeys {
		if _, err := keyring.Get(service, key); !errors.Is(err, keyring.ErrNotFound) {
			t.Fatalf("old chunk remains after replacing credential: %v", err)
		}
	}
	if got, err := keyring.Get(service, key); err != nil || got != "short replacement" {
		t.Fatalf("short replacement was not stored directly: %v", err)
	}

	if err := ks.Set(key, value); err != nil {
		t.Fatal(err)
	}
	chunkKeys = osCredentialParts(t, key, value)
	if err := ks.Delete(key); err != nil {
		t.Fatal(err)
	}
	for _, key := range append(chunkKeys, key) {
		if _, err := keyring.Get(service, key); !errors.Is(err, keyring.ErrNotFound) {
			t.Fatalf("entry remains after deleting credential: %v", err)
		}
	}
}

func osCredentialParts(t *testing.T, key, want string) []string {
	t.Helper()
	marker, err := keyring.Get(config.AppServiceName, key)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Split(marker, ":")
	if len(fields) != 3 || fields[0] != "fedlite-chunks-v1" {
		t.Fatal("expected the canonical credential to point to chunks")
	}
	count, err := strconv.Atoi(fields[2])
	if err != nil || count < 2 {
		t.Fatalf("invalid chunk count: %v", err)
	}
	var keys []string
	var reconstructed strings.Builder
	for i := range count {
		chunkKey := fmt.Sprintf("__fedlite_chunks_%s_%d", fields[1], i)
		chunk, err := keyring.Get(config.AppServiceName, chunkKey)
		if err != nil || len(chunk) > 256 || !utf8.ValidString(chunk) {
			t.Fatalf("invalid keyring chunk %d (%d bytes): %v", i, len(chunk), err)
		}
		keys = append(keys, chunkKey)
		reconstructed.WriteString(chunk)
	}
	if reconstructed.String() != want {
		t.Fatal("keyring chunks did not reproduce the credential")
	}
	return keys
}

func TestOAuthTokenRoundTripsThroughOSKeyring(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	keyring.MockInit()
	ks := config.NewKeystore(config.NewPaths(dir), true)
	store := llm.NewOAuthTokenStore(ks)
	want := llm.ChatGPTToken{
		AccessToken:  strings.Repeat("a", 6000),
		RefreshToken: strings.Repeat("r", 5000),
		ExpiresAt:    time.Now().UTC().Add(time.Hour).Truncate(time.Second),
	}
	if err := store.SaveToken(want); err != nil {
		t.Fatal(err)
	}
	marker, err := keyring.Get(config.AppServiceName, "chatgpt_oauth_token")
	if err != nil || !strings.HasPrefix(marker, "fedlite-chunks-v1:") {
		t.Fatalf("missing OAuth keyring chunk marker: %v", err)
	}
	if _, err := keyring.Get(config.AppServiceName, "chatgpt_token_chunk_count"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("unexpected explicit OAuth chunk count: %v", err)
	}
	if got, err := store.GetToken(t.Context()); got != want || err != nil {
		t.Fatalf("OAuth token did not round-trip: %v", err)
	}
	if err := ks.Delete("chatgpt_oauth_token"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetToken(t.Context()); err == nil {
		t.Fatal("OAuth token remains after clearing")
	}
}
