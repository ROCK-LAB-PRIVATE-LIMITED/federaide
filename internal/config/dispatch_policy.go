package config

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/contractor"
)

var ErrInvalidDispatchIdentity = errors.New("invalid dispatch peer identity")
var ErrInvalidContractorDispatch = errors.New("invalid contractor dispatch profile")

type BackgroundStatePermissions struct {
	Memory bool `json:"memory,omitempty"`
	Affect bool `json:"affect,omitempty"`
}

type IncomingDispatchPolicy struct {
	Tools       []string                   `json:"tools,omitempty"`
	Contractors map[string]string          `json:"contractors,omitempty"`
	State       BackgroundStatePermissions `json:"state,omitzero"`
}

func incomingDispatchKey(teamDir, peer string) string {
	return "incoming_dispatch_tools:" + TeamStorageDir(filepath.Clean(ExpandPath(teamDir))) + ":" + peer
}

func (k *Keystore) IncomingDispatchPolicy(teamDir, peer string) (IncomingDispatchPolicy, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return IncomingDispatchPolicy{}, err
	}
	defer wipeSecretValues(entries)
	if decoded, err := hex.DecodeString(peer); err != nil || len(decoded) != 32 {
		return IncomingDispatchPolicy{}, ErrInvalidDispatchIdentity
	}
	raw, ok := entries[incomingDispatchKey(teamDir, peer)]
	if !ok {
		return IncomingDispatchPolicy{State: BackgroundStatePermissions{Memory: true}}, nil
	}
	var policy IncomingDispatchPolicy
	// Older grants stored only the tool list. Both state permissions default off.
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
		err = json.Unmarshal(raw, &policy.Tools)
	} else {
		err = json.Unmarshal(raw, &policy)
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
	// Bind each approved contractor to the configured profile and fixed folder.
	policy.Contractors = nil
	for _, name := range policy.Tools {
		if !strings.HasPrefix(name, contractor.Prefix) {
			continue
		}
		p, ok := Contractor(name)
		if !ok || p.Folder == "" {
			return ErrInvalidContractorDispatch
		}
		folder, err := contractor.ResolveFolder(p.Folder, "")
		if err != nil {
			return ErrInvalidContractorDispatch
		}
		if policy.Contractors == nil {
			policy.Contractors = make(map[string]string)
		}
		policy.Contractors[name] = p.Fingerprint(folder)
	}
	key := incomingDispatchKey(teamDir, peer)
	clear(entries[key])
	// An empty policy explicitly opts out of memory. Only absent records inherit defaults.
	entries[key], err = json.Marshal(policy)
	if err != nil {
		return err
	}
	return k.writeFallbackMapLocked(entries, k.masterPass)
}
