package config

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

var ErrInvalidDispatchIdentity = errors.New("invalid dispatch peer identity")

type BackgroundStatePermissions struct {
	Memory bool `json:"memory,omitempty"`
	Affect bool `json:"affect,omitempty"`
}

type IncomingDispatchPolicy struct {
	Tools []string                   `json:"tools,omitempty"`
	State BackgroundStatePermissions `json:"state,omitzero"`
}

func incomingDispatchKey(teamDir, peer string) string {
	return "incoming_dispatch_tools:" + filepath.Clean(ExpandPath(teamDir)) + ":" + peer
}

func (k *Keystore) IncomingDispatchPolicy(teamDir, peer string) (IncomingDispatchPolicy, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return IncomingDispatchPolicy{}, err
	}
	defer wipeSecretValues(entries)
	var policy IncomingDispatchPolicy
	if raw, ok := entries[incomingDispatchKey(teamDir, peer)]; ok {
		// Older grants stored only the tool list. Both state permissions default off.
		if strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
			err = json.Unmarshal(raw, &policy.Tools)
		} else {
			err = json.Unmarshal(raw, &policy)
		}
	}
	return policy, err
}

func (k *Keystore) SaveIncomingDispatchPolicy(teamDir, peer, password string, policy IncomingDispatchPolicy) error {
	if decoded, err := hex.DecodeString(peer); err != nil || len(decoded) != 32 {
		return ErrInvalidDispatchIdentity
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.unlocked {
		return ErrKeystoreLocked
	}
	if password == "" || subtle.ConstantTimeCompare([]byte(password), []byte(k.masterPass)) != 1 {
		return ErrInvalidMasterPassword
	}
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return err
	}
	defer wipeSecretValues(entries)
	tools := slices.DeleteFunc(slices.Clone(policy.Tools), func(name string) bool { return strings.TrimSpace(name) == "" })
	slices.Sort(tools)
	policy.Tools = slices.Compact(tools)
	key := incomingDispatchKey(teamDir, peer)
	clear(entries[key])
	if len(policy.Tools) == 0 && policy.State == (BackgroundStatePermissions{}) {
		delete(entries, key)
	} else {
		entries[key], err = json.Marshal(policy)
		if err != nil {
			return err
		}
	}
	return k.writeFallbackMapLocked(entries, k.masterPass)
}
