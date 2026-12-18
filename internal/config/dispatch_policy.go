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

func incomingDispatchKey(teamDir, peer string) string {
	return "incoming_dispatch_tools:" + filepath.Clean(ExpandPath(teamDir)) + ":" + peer
}

func (k *Keystore) IncomingDispatchTools(teamDir, peer string) ([]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return nil, err
	}
	defer wipeSecretValues(entries)
	var tools []string
	if raw, ok := entries[incomingDispatchKey(teamDir, peer)]; ok {
		err = json.Unmarshal(raw, &tools)
	}
	return tools, err
}

func (k *Keystore) SaveIncomingDispatchTools(teamDir, peer, password string, tools []string) error {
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
	tools = slices.DeleteFunc(slices.Clone(tools), func(name string) bool { return strings.TrimSpace(name) == "" })
	slices.Sort(tools)
	key := incomingDispatchKey(teamDir, peer)
	clear(entries[key])
	if len(tools) == 0 {
		delete(entries, key)
	} else {
		entries[key], err = json.Marshal(slices.Compact(tools))
		if err != nil {
			return err
		}
	}
	return k.writeFallbackMapLocked(entries, k.masterPass)
}
