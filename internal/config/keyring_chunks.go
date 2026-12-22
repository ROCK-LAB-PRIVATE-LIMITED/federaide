package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
)

const keyringChunkSize = 256
const keyringEncodedMarker = "fedlite-chunks-b64-v1:"
const keyringChunkMarker = "fedlite-chunks-v1:"

func splitKeyringValue(value string) []string {
	var chunks []string
	for start := 0; start < len(value); {
		end := min(start+keyringChunkSize, len(value))
		for end < len(value) && end > start && !utf8.RuneStart(value[end]) {
			end--
		}
		if end == start {
			end = min(start+keyringChunkSize, len(value))
		}
		chunks = append(chunks, value[start:end])
		start = end
	}
	return chunks
}

// The original credential remains the only entry read for short values.
// For long values it points to a complete set of chunks under a fresh ID.
type keyringChunks struct {
	id      string
	count   int
	encoded bool
}

func parseKeyringChunks(value string) keyringChunks {
	payload, encoded := strings.CutPrefix(value, keyringEncodedMarker)
	if !encoded {
		payload, _ = strings.CutPrefix(value, keyringChunkMarker)
	}
	if payload == value {
		return keyringChunks{}
	}
	id, n, ok := strings.Cut(payload, ":")
	count, err := strconv.Atoi(n)
	if !ok || len(id) < 26 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" || err != nil || count < 1 {
		return keyringChunks{}
	}
	return keyringChunks{id: id, count: count, encoded: encoded}
}

func (chunks keyringChunks) key(index int) string {
	return fmt.Sprintf("__fedlite_chunks_%s_%d", chunks.id, index)
}

func (chunks keyringChunks) remove() {
	for index := range chunks.count {
		_ = keyring.Delete(AppServiceName, chunks.key(index))
	}
}

func (k *Keystore) getOSSecret(key string) (string, error) {
	k.osMu.Lock()
	defer k.osMu.Unlock()
	value, err := keyring.Get(AppServiceName, key)
	if err != nil {
		return "", err
	}
	chunks := parseKeyringChunks(value)
	if chunks.count == 0 {
		return value, nil
	}
	var result strings.Builder
	for index := range chunks.count {
		part, err := keyring.Get(AppServiceName, chunks.key(index))
		if err != nil {
			return "", fmt.Errorf("read credential chunk %d: %v", index+1, err)
		}
		result.WriteString(part)
	}
	if chunks.encoded {
		decoded, err := base64.RawStdEncoding.DecodeString(result.String())
		return string(decoded), err
	}
	return result.String(), nil
}

func (k *Keystore) setOSSecret(key, value string) error {
	k.osMu.Lock()
	defer k.osMu.Unlock()
	previous, _ := keyring.Get(AppServiceName, key)
	// Passwordless GNOME keyrings serialize the secret on one physical line.
	marker := keyringChunkMarker
	encoded := strings.ContainsAny(value, "\r\n\x00")
	if encoded {
		value = base64.RawStdEncoding.EncodeToString([]byte(value))
		marker = keyringEncodedMarker
	}
	chunks := keyringChunks{}
	if encoded || len(value) > keyringChunkSize || strings.HasPrefix(value, keyringChunkMarker) || strings.HasPrefix(value, keyringEncodedMarker) {
		chunks.id = rand.Text()
		for index, part := range splitKeyringValue(value) {
			if err := keyring.Set(AppServiceName, chunks.key(index), part); err != nil {
				chunks.remove()
				return err
			}
			chunks.count++
		}
		value = marker + chunks.id + ":" + strconv.Itoa(chunks.count)
	}
	if err := keyring.Set(AppServiceName, key, value); err != nil {
		chunks.remove()
		return err
	}
	parseKeyringChunks(previous).remove()
	return nil
}

func (k *Keystore) deleteOSSecret(key string) error {
	k.osMu.Lock()
	defer k.osMu.Unlock()
	value, _ := keyring.Get(AppServiceName, key)
	if err := keyring.Delete(AppServiceName, key); err != nil {
		return err
	}
	parseKeyringChunks(value).remove()
	return nil
}

// MigrateLegacySecret reads an old explicitly chunked value, writes the new entry,
// and then removes the old keys. The caller serializes operations for this secret.
func (k *Keystore) MigrateLegacySecret(key, countKey, prefix, oldKey string) (string, error) {
	count, err := k.legacyChunkCount(countKey)
	if err != nil {
		return "", err
	}
	var value string
	if count > 0 {
		var chunks strings.Builder
		for index := range count {
			part, err := k.Get(fmt.Sprintf("%s%d", prefix, index))
			if err != nil {
				return "", fmt.Errorf("read legacy credential chunk %d: %w", index+1, err)
			}
			chunks.WriteString(part)
		}
		value = chunks.String()
	} else if oldKey != "" {
		value, err = k.Get(oldKey)
		if err != nil {
			return "", err
		}
	} else {
		return "", ErrSecretNotFound
	}
	if err := k.Set(key, value); err != nil {
		return "", err
	}
	// The new value is durable. A later write or clear can retry cleanup.
	_ = k.RemoveLegacySecret(countKey, prefix, oldKey)
	return value, nil
}

// RemoveLegacySecret removes only entries with a recorded chunk count.
func (k *Keystore) RemoveLegacySecret(countKey, prefix, oldKey string) error {
	count, err := k.legacyChunkCount(countKey)
	if err != nil {
		return err
	}
	for index := range count {
		if err := k.Delete(fmt.Sprintf("%s%d", prefix, index)); err != nil {
			return err
		}
	}
	if count > 0 {
		if err := k.Delete(countKey); err != nil {
			return err
		}
	}
	if oldKey != "" {
		if _, err := k.Get(oldKey); !errors.Is(err, ErrSecretNotFound) {
			if err != nil {
				return err
			}
			return k.Delete(oldKey)
		}
	}
	return nil
}

func (k *Keystore) legacyChunkCount(key string) (int, error) {
	raw, err := k.Get(key)
	if errors.Is(err, ErrSecretNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || count <= 0 {
		return 0, fmt.Errorf("invalid legacy credential chunk count")
	}
	return count, nil
}
