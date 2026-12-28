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
	scope, _ := json.Marshal([]string{TeamStorageDir(filepath.Clean(ExpandPath(team))), agent, ref})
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
	contractorThreadIndexMu.Lock()
	defer contractorThreadIndexMu.Unlock()
	key := threadKey(team, agent, ref)
	cached, err := k.GetSecret(key)
	defer clear(cached)
	if err != nil || string(cached) != string(raw) {
		if err := k.SetSecret(key, raw); err != nil {
			return "", err
		}
	}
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
	_ = k.saveContractorThreadIndex(contractorThreadIndexKey(team, agent, thread.Tool), threads)
	return ref, nil
}

// ForgetContractorThread removes the local reference and index entry. The
// contractor's own session is outside the keystore and remains untouched.
func (k *Keystore) ForgetContractorThread(team, agent, tool, ref string) error {
	contractorThreadIndexMu.Lock()
	defer contractorThreadIndexMu.Unlock()
	thread, err := k.ContractorThread(team, agent, ref)
	if err != nil {
		return err
	}
	if thread.Tool != tool {
		return ErrSecretNotFound
	}
	threads, err := k.RecentContractorThreads(team, agent, tool)
	if err != nil {
		return err
	}
	remaining := slices.DeleteFunc(slices.Clone(threads), func(item SavedContractorThread) bool { return item.Reference == ref })
	if len(remaining) == len(threads) {
		return k.Delete(threadKey(team, agent, ref))
	}
	key := contractorThreadIndexKey(team, agent, tool)
	if err := k.saveContractorThreadIndex(key, remaining); err != nil {
		return err
	}
	if err := k.Delete(threadKey(team, agent, ref)); err != nil {
		return errors.Join(err, k.saveContractorThreadIndex(key, threads))
	}
	return nil
}

func (k *Keystore) saveContractorThreadIndex(key string, threads []SavedContractorThread) error {
	if len(threads) == 0 {
		return k.Delete(key)
	}
	data, err := json.Marshal(threads)
	if err != nil {
		return err
	}
	defer clear(data)
	return k.SetSecret(key, data)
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
