package config

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIncomingDispatchToolsDefaultDenyAndStayScoped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc.json")
	k := &Keystore{fallbackPath: path}
	peer, otherPeer := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if err := k.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	check := func(keyring *Keystore, team, identity string, expected []string) {
		t.Helper()
		got, err := keyring.IncomingDispatchPolicy(team, identity)
		if err != nil || !slices.Equal(got.Tools, expected) {
			t.Fatalf("incoming grants %v, want %v: %v", got, expected, err)
		}
	}
	check(k, dir, peer, nil)
	if err := k.SaveIncomingDispatchPolicy(dir, peer, "wrong", IncomingDispatchPolicy{Tools: []string{"read"}, State: BackgroundStatePermissions{Memory: true}}); !errors.Is(err, ErrInvalidMasterPassword) {
		t.Fatalf("saved without valid authorization: %v", err)
	}
	check(k, dir, peer, nil)
	if err := k.SaveIncomingDispatchPolicy(dir, peer, "password", IncomingDispatchPolicy{Tools: []string{"read", "read"}}); err != nil {
		t.Fatal(err)
	}
	instance := &Keystore{fallbackPath: path}
	if _, err := instance.IncomingDispatchPolicy(dir, peer); !errors.Is(err, ErrKeystoreLocked) {
		t.Fatalf("an unopened keyring exposed the policy: %v", err)
	}
	if err := instance.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	check(instance, dir, peer, []string{"read"})
	check(instance, dir, otherPeer, nil)
	check(instance, filepath.Join(dir, "different-receiver"), peer, nil)
	if err := k.SaveIncomingDispatchPolicy(dir, peer, "password", IncomingDispatchPolicy{}); err != nil {
		t.Fatal(err)
	}
	check(instance, dir, peer, nil)
	reopened := &Keystore{fallbackPath: path}
	if err := reopened.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	policy, err := reopened.IncomingDispatchPolicy(dir, peer)
	if err != nil || policy.State != (BackgroundStatePermissions{}) {
		t.Fatalf("explicit NoMem lost on restart: %+v %v", policy, err)
	}
}

func TestIncomingDispatchStatePermissionsAreIndependentOfToolsAndOtherTeams(t *testing.T) {
	dir := t.TempDir()
	k := &Keystore{fallbackPath: filepath.Join(dir, "keystore.enc.json")}
	peer := strings.Repeat("a", 64)
	if err := k.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	k.mu.Lock()
	err := k.writeFallbackMapLocked(map[string]json.RawMessage{incomingDispatchKey(dir, peer): json.RawMessage(`["read"]`)}, k.masterPass)
	k.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := k.IncomingDispatchPolicy(dir, peer)
	if err != nil || !slices.Equal(legacy.Tools, []string{"read"}) || legacy.State != (BackgroundStatePermissions{}) {
		t.Fatalf("legacy tools should keep both state permissions off: %+v %v", legacy, err)
	}
	for _, state := range []BackgroundStatePermissions{{Memory: true}, {Affect: true}, {Memory: true, Affect: true}, {}} {
		if err := k.SaveIncomingDispatchPolicy(dir, peer, "password", IncomingDispatchPolicy{State: state}); err != nil {
			t.Fatal(err)
		}
		got, err := k.IncomingDispatchPolicy(dir, peer)
		if err != nil || got.State != state || len(got.Tools) != 0 {
			t.Fatalf("state permissions should round-trip with no tools: %+v %v", got, err)
		}
		other, err := k.IncomingDispatchPolicy(dir, strings.Repeat("b", 64))
		if err != nil || other.State != (BackgroundStatePermissions{Memory: true}) || len(other.Tools) != 0 {
			t.Fatalf("another sender inherited the saved settings: %+v %v", other, err)
		}
	}
}
