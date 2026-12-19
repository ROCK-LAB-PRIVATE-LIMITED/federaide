package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/contractor"
)

type ContractorResume struct {
	Reference string `json:"reference"`
	Tool      string `json:"tool"`
}

type SavedContractorThread struct {
	Reference string    `json:"resume_ref"`
	Folder    string    `json:"folder"`
	Harness   string    `json:"harness,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

var contractorThreadIndexMu sync.Mutex

func contractorThreadIndexKey(team, agent, tool string) string {
	return threadKey(team, agent, "index:"+tool)
}

func (k *Keystore) RecentContractorThreads(team, agent, tool string) ([]SavedContractorThread, error) {
	data, err := k.GetSecret(contractorThreadIndexKey(team, agent, tool))
	defer clear(data)
	if errors.Is(err, ErrSecretNotFound) {
		return []SavedContractorThread{}, nil
	}
	if err != nil {
		return nil, err
	}
	var threads []SavedContractorThread
	if err := json.Unmarshal(data, &threads); err != nil {
		return nil, err
	}
	return threads, nil
}

func threadKey(team, agent, ref string) string {
	scope, _ := json.Marshal([]string{filepath.Clean(ExpandPath(team)), agent, ref})
	digest := sha256.Sum256(scope)
	return "contractor-thread:" + hex.EncodeToString(digest[:])
}

func validThreadReference(ref string) bool {
	value, ok := strings.CutPrefix(ref, "contractor-thread-")
	_, err := hex.DecodeString(value)
	return ok && len(value) == 32 && err == nil
}

func (k *Keystore) RememberContractorThread(team, agent string, thread contractor.Thread, updatedAt time.Time, harness string) (string, error) {
	raw, err := json.Marshal(thread)
	if err != nil {
		return "", err
	}
	defer clear(raw)
	digest := sha256.Sum256(raw)
	ref := "contractor-thread-" + hex.EncodeToString(digest[:16])
	key := threadKey(team, agent, ref)
	cached, err := k.GetSecret(key)
	defer clear(cached)
	if err != nil || string(cached) != string(raw) {
		if err := k.SetSecret(key, raw); err != nil {
			return "", err
		}
	}
	contractorThreadIndexMu.Lock()
	defer contractorThreadIndexMu.Unlock()
	threads, err := k.RecentContractorThreads(team, agent, thread.Tool)
	if err != nil {
		return ref, nil
	}
	for _, item := range threads {
		if item.Reference != ref {
			continue
		}
		if !updatedAt.After(item.UpdatedAt) && (item.Harness != "" || harness == "") {
			return ref, nil
		}
		if harness == "" {
			harness = item.Harness
		}
		if item.UpdatedAt.After(updatedAt) {
			updatedAt = item.UpdatedAt
		}
		break
	}
	threads = slices.DeleteFunc(threads, func(item SavedContractorThread) bool { return item.Reference == ref })
	threads = append([]SavedContractorThread{{Reference: ref, Folder: thread.Folder, Harness: harness, UpdatedAt: updatedAt}}, threads...)
	slices.SortStableFunc(threads, func(a, b SavedContractorThread) int {
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	threads = threads[:min(20, len(threads))]
	if encoded, err := json.Marshal(threads); err == nil {
		_ = k.SetSecret(contractorThreadIndexKey(team, agent, thread.Tool), encoded)
		clear(encoded)
	}
	return ref, nil
}

func (k *Keystore) ContractorThread(team, agent, ref string) (contractor.Thread, error) {
	var thread contractor.Thread
	if !validThreadReference(ref) {
		return thread, ErrSecretNotFound
	}
	raw, err := k.GetSecret(threadKey(team, agent, ref))
	if err != nil {
		return thread, err
	}
	defer clear(raw)
	if json.Unmarshal(raw, &thread) != nil {
		return thread, errors.New("invalid saved contractor thread")
	}
	return thread, nil
}
