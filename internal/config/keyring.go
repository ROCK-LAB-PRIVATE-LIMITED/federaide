/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package config

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zalando/go-keyring"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

var (
	ErrKeystoreLocked        = errors.New("encrypted keystore is locked; unlock with master password first")
	ErrInvalidMasterPassword = errors.New("invalid master password")
	ErrSecretNotFound        = errors.New("secret not found")
	forceDisableOSKeychain   atomic.Bool
	useLightKDF              atomic.Bool
)

func SetDisableOSKeychain(disable bool) {
	forceDisableOSKeychain.Store(disable)
}

func SetLightKDF(light bool) {
	useLightKDF.Store(light)
}

type encryptedFileEnvelope struct {
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
	KDFMem     uint32 `json:"kdf_mem,omitempty"`
	KDFTime    uint32 `json:"kdf_time,omitempty"`
	KDFThreads uint8  `json:"kdf_threads,omitempty"`
}

type Keystore struct {
	managedSecretsMu sync.Mutex
	osMu             sync.Mutex
	mu               sync.RWMutex
	paths            *Paths
	useOS            bool
	fallbackPath     string
	masterPass       string
	unlocked         bool
	unlockReady      chan struct{}
	fallbackCache    []byte
	fallbackLoaded   bool
	cachedSalt       []byte
	cachedKey        []byte
	cachedMem        uint32
	cachedTime       uint32
	cachedThreads    uint8
}

func NewKeystore(paths *Paths, useOSKeychain bool) *Keystore {
	if forceDisableOSKeychain.Load() {
		useOSKeychain = false
	}
	return &Keystore{
		paths:        paths,
		useOS:        useOSKeychain,
		fallbackPath: filepath.Join(SysDir(), "keystore.enc.json"),
	}
}

func (k *Keystore) SetUseOSKeychain(useOS bool) {
	if forceDisableOSKeychain.Load() {
		useOS = false
	}
	k.mu.Lock()
	k.useOS = useOS
	k.mu.Unlock()
}

func (k *Keystore) IsOSKeychainAvailable() bool {
	if forceDisableOSKeychain.Load() || !k.useOS {
		return false
	}
	_, err := keyring.Get(AppServiceName, "__fedlite_probe__")
	return err == nil || errors.Is(err, keyring.ErrNotFound)
}

func (k *Keystore) NeedsUnlock() bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.unlocked {
		return false
	}
	// A policy store opened in the encrypted keyring stays there if the
	// user later switches the preferred backend for other credentials.
	if backend, _ := k.protectedEntryBackend(toolPolicyBackend, false); backend == "encrypted" {
		return true
	}
	if !forceDisableOSKeychain.Load() && k.useOS {
		_, err := keyring.Get(AppServiceName, "__fedlite_probe__")
		if err == nil || errors.Is(err, keyring.ErrNotFound) {
			return false
		}
	}
	return true
}

func (k *Keystore) activeKDFParams() (mem uint32, iter uint32, threads uint8) {
	if useLightKDF.Load() {
		return 8 * 1024, 2, 1
	}
	return 64 * 1024, 3, 4
}

// WaitForUnlock lets startup workers wait without blocking the password UI.
// The OS keychain may already be usable without a password prompt.
func (k *Keystore) WaitForUnlock(ctx context.Context) error {
	if !k.NeedsUnlock() {
		return ctx.Err()
	}
	k.mu.Lock()
	if k.unlocked {
		k.mu.Unlock()
		return ctx.Err()
	}
	if k.unlockReady == nil {
		k.unlockReady = make(chan struct{})
	}
	ready := k.unlockReady
	k.mu.Unlock()
	select {
	case <-ready:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (k *Keystore) notifyUnlockedLocked() {
	if k.unlockReady != nil {
		close(k.unlockReady)
		k.unlockReady = nil
	}
}

func (k *Keystore) Unlock(password string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if password == "" {
		return errors.New("master password cannot be empty")
	}
	raw, err := os.ReadFile(k.fallbackPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(raw) != 0 {
		oldKey := append([]byte(nil), k.cachedKey...)
		oldSalt, oldMem, oldTime, oldThreads := k.cachedSalt, k.cachedMem, k.cachedTime, k.cachedThreads
		pt, err := k.openFallbackLocked(raw, password)
		if err != nil {
			clear(k.cachedKey)
			k.cachedKey, k.cachedSalt = oldKey, oldSalt
			k.cachedMem, k.cachedTime, k.cachedThreads = oldMem, oldTime, oldThreads
			return fmt.Errorf("%w: %w", ErrInvalidMasterPassword, err)
		}
		clear(oldKey)
		valid := json.Valid(pt)
		clear(pt)
		if !valid {
			return errors.New("invalid encrypted keystore data")
		}
	}
	k.masterPass = password
	k.unlocked = true
	k.fallbackCache = raw
	k.fallbackLoaded = true
	k.notifyUnlockedLocked()
	return nil
}

func (k *Keystore) ResetFallbackKeystore(newPassword string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if newPassword == "" {
		return errors.New("master password cannot be empty")
	}
	_ = os.Remove(k.fallbackPath)
	k.masterPass = newPassword
	k.unlocked = true
	k.fallbackCache = nil
	k.fallbackLoaded = true
	k.cachedSalt = nil
	clear(k.cachedKey)
	k.cachedKey = nil
	if err := k.writeFallbackMapLocked(nil, newPassword); err != nil {
		k.unlocked = false
		return err
	}
	k.notifyUnlockedLocked()
	return nil
}

func (k *Keystore) deriveKeyParams(password string, salt []byte, mem, iter uint32, threads uint8) []byte {
	if len(k.cachedKey) == chacha20poly1305.KeySize &&
		password == k.masterPass &&
		bytes.Equal(salt, k.cachedSalt) &&
		mem == k.cachedMem && iter == k.cachedTime && threads == k.cachedThreads {
		return k.cachedKey
	}
	dk := argon2.IDKey([]byte(password), salt, iter, mem, threads, chacha20poly1305.KeySize)
	k.cachedSalt = append([]byte(nil), salt...)
	clear(k.cachedKey)
	k.cachedKey = dk
	k.cachedMem = mem
	k.cachedTime = iter
	k.cachedThreads = threads
	return dk
}

func (k *Keystore) openFallbackLocked(raw []byte, password string) ([]byte, error) {
	if len(raw) == 0 {
		return []byte("{}"), nil
	}
	var env encryptedFileEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, err
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, err
	}
	mem, iter, threads := env.KDFMem, env.KDFTime, env.KDFThreads
	if mem == 0 || iter == 0 || threads == 0 {
		mem, iter, threads = 64*1024, 3, 4
	}
	aead, err := chacha20poly1305.NewX(k.deriveKeyParams(password, salt, mem, iter, threads))
	if err != nil {
		return nil, err
	}
	if len(nonce) != aead.NonceSize() {
		return nil, errors.New("invalid encrypted keystore nonce")
	}
	return aead.Open(nil, nonce, ct, nil)
}

func (k *Keystore) readFallbackMapLocked() (map[string]json.RawMessage, error) {
	if !k.fallbackLoaded {
		raw, err := os.ReadFile(k.fallbackPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		k.fallbackCache, k.fallbackLoaded = raw, true
	}
	pt, err := k.openFallbackLocked(k.fallbackCache, k.masterPass)
	if err != nil {
		return nil, err
	}
	defer clear(pt)
	m := make(map[string]json.RawMessage)
	if err := json.Unmarshal(pt, &m); err != nil {
		wipeSecretValues(m)
		return nil, err
	}
	if m == nil {
		m = make(map[string]json.RawMessage)
	}
	return m, nil
}

func wipeSecretValues(m map[string]json.RawMessage) {
	for _, value := range m {
		clear(value)
	}
}

func (k *Keystore) writeFallbackMapLocked(m map[string]json.RawMessage, password string) error {
	// Keys are identifiers. Values are already encoded and must stay out of
	// encoding/json's pooled output buffer.
	keys := make(map[string][]byte, len(m))
	size := 2
	for key, value := range m {
		encoded, err := json.Marshal(key)
		if err != nil {
			return err
		}
		keys[key] = encoded
		size += len(encoded) + len(value) + 2
	}
	pt := make([]byte, 0, size)
	pt = append(pt, '{')
	for key, value := range m {
		if len(pt) > 1 {
			pt = append(pt, ',')
		}
		pt = append(pt, keys[key]...)
		pt = append(pt, ':')
		pt = append(pt, value...)
	}
	pt = append(pt, '}')
	defer clear(pt)
	var salt, dk []byte
	var mem, iter uint32
	var threads uint8
	if len(k.cachedKey) == chacha20poly1305.KeySize && len(k.cachedSalt) == 16 && password == k.masterPass {
		salt = k.cachedSalt
		dk = k.cachedKey
		mem, iter, threads = k.cachedMem, k.cachedTime, k.cachedThreads
	} else {
		salt = make([]byte, 16)
		if _, err := io.ReadFull(rand.Reader, salt); err != nil {
			return err
		}
		mem, iter, threads = k.activeKDFParams()
		dk = k.deriveKeyParams(password, salt, mem, iter, threads)
	}
	aead, err := chacha20poly1305.NewX(dk)
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	ct := aead.Seal(nil, nonce, pt, nil)
	env := encryptedFileEnvelope{
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ct),
		KDFMem:     mem,
		KDFTime:    iter,
		KDFThreads: threads,
	}
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	if err := AtomicWriteFile(k.fallbackPath, b, 0o600); err != nil {
		return err
	}
	k.fallbackCache, k.fallbackLoaded = b, true
	return nil
}

func (k *Keystore) Get(userKey string) (string, error) {
	value, err := k.GetSecret(userKey)
	defer clear(value)
	return string(value), err
}

// GetSecret returns an owned buffer. The caller must clear it after use.
func (k *Keystore) GetSecret(userKey string) ([]byte, error) {
	k.mu.RLock()
	useOS := !forceDisableOSKeychain.Load() && k.useOS
	k.mu.RUnlock()

	if useOS {
		val, err := k.getOSSecret(userKey)
		if err == nil {
			return []byte(val), nil
		}
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, ErrSecretNotFound
		}
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.unlocked {
		return nil, ErrKeystoreLocked
	}
	m, err := k.readFallbackMapLocked()
	if err != nil {
		return nil, err
	}
	defer wipeSecretValues(m)
	value, ok := m[userKey]
	if !ok {
		return nil, ErrSecretNotFound
	}
	var decoded SecretBytes
	err = decoded.UnmarshalJSON(value)
	return decoded, err
}

func (k *Keystore) Set(userKey, value string) error {
	secret := []byte(value)
	defer clear(secret)
	return k.SetSecret(userKey, secret)
}

func (k *Keystore) SetSecret(userKey string, value []byte) error {
	k.mu.RLock()
	useOS := !forceDisableOSKeychain.Load() && k.useOS
	k.mu.RUnlock()

	if useOS {
		if err := k.setOSSecret(userKey, string(value)); err == nil {
			return nil
		}
	}
	return k.updateFallback(userKey, QuoteSecret(value), false)
}

func (k *Keystore) Delete(userKey string) error {
	k.mu.RLock()
	useOS := !forceDisableOSKeychain.Load() && k.useOS
	k.mu.RUnlock()

	if useOS {
		err := k.deleteOSSecret(userKey)
		if err == nil || errors.Is(err, keyring.ErrNotFound) {
			return nil
		}
	}
	return k.updateFallback(userKey, nil, true)
}

func (k *Keystore) updateFallback(userKey string, value []byte, remove bool) error {
	defer clear(value)
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.unlocked {
		return ErrKeystoreLocked
	}
	// Another team or bridge instance may have saved grants since our
	// last read. Merge this change into the current file, not the cache.
	k.fallbackLoaded = false
	m, err := k.readFallbackMapLocked()
	if err != nil {
		return err
	}
	defer wipeSecretValues(m)
	clear(m[userKey])
	if remove {
		delete(m, userKey)
	} else {
		m[userKey] = value
	}
	return k.writeFallbackMapLocked(m, k.masterPass)
}

func (k *Keystore) AgentKeyringUser(agentName string, isBackup bool) string {
	prefix := "agent_key"
	if isBackup {
		prefix = "agent_backup_key"
	}
	return fmt.Sprintf("%s_%s_%s", prefix, k.paths.TeamTag(), AgentCredentialName(agentName))
}

func AgentCredentialName(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), " ", "_")
}

func (k *Keystore) GetAgentAPIKey(agentName string, isBackup bool) string {
	val, err := k.Get(k.AgentKeyringUser(agentName, isBackup))
	if err != nil {
		return ""
	}
	return val
}

func (k *Keystore) SetAgentAPIKey(agentName string, isBackup bool, key string) error {
	user := k.AgentKeyringUser(agentName, isBackup)
	if strings.TrimSpace(key) == "" {
		return k.Delete(user)
	}
	return k.Set(user, strings.TrimSpace(key))
}

func (k *Keystore) GetEmbeddingAPIKey() string {
	val, err := k.Get("embedding_api_key")
	if err != nil {
		return ""
	}
	return val
}

func (k *Keystore) SetEmbeddingAPIKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return k.Delete("embedding_api_key")
	}
	return k.Set("embedding_api_key", strings.TrimSpace(key))
}
