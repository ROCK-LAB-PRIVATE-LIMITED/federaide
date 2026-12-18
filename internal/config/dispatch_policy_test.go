package config

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIncomingDispatchPermissionsDefaultDenyAndStayScoped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc.json")
	k := &Keystore{fallbackPath: path}
	peer, otherPeer := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if err := k.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	check := func(keyring *Keystore, team, identity string, expected []string) {
		t.Helper()
		got, err := keyring.IncomingDispatchTools(team, identity)
		if err != nil || !slices.Equal(got, expected) {
			t.Fatalf("incoming grants %v, want %v: %v", got, expected, err)
		}
	}
	check(k, dir, peer, nil)
	if err := k.SaveIncomingDispatchTools(dir, peer, "wrong", []string{"read"}); !errors.Is(err, ErrInvalidMasterPassword) {
		t.Fatalf("saved without valid authorization: %v", err)
	}
	check(k, dir, peer, nil)
	if err := k.SaveIncomingDispatchTools(dir, peer, "password", []string{"read", "read"}); err != nil {
		t.Fatal(err)
	}
	instance := &Keystore{fallbackPath: path}
	if _, err := instance.IncomingDispatchTools(dir, peer); !errors.Is(err, ErrKeystoreLocked) {
		t.Fatalf("an unopened keyring exposed the policy: %v", err)
	}
	if err := instance.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	check(instance, dir, peer, []string{"read"})
	check(instance, dir, otherPeer, nil)
	check(instance, filepath.Join(dir, "different-receiver"), peer, nil)
	if err := k.SaveIncomingDispatchTools(dir, peer, "password", nil); err != nil {
		t.Fatal(err)
	}
	check(instance, dir, peer, nil)
}
