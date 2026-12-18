package activeskill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
)

func scheduledFingerprint(ctx context.Context, logic string, manifest Manifest) (string, error) {
	root, err := os.OpenRoot(logic)
	if err != nil {
		return "", err
	}
	defer root.Close()
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	if err := encoder.Encode(manifest); err != nil {
		return "", err
	}
	remaining := int64(treeLimit)
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Name() == ".git" || entry.Name() == "__pycache__" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		data, err := readLimited(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		remaining -= int64(len(data))
		if remaining < 0 {
			return invalid()
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return encoder.Encode([]any{path, info.Mode().Perm() & 0o100, sha256.Sum256(data)})
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (l Library) ScheduledFingerprint(ctx context.Context, name string) (string, error) {
	path, err := l.dir(false, name)
	if err != nil {
		return "", err
	}
	manifest, err := parseManifest(path)
	if err != nil || !manifest.Passed {
		return "", invalid()
	}
	return scheduledFingerprint(ctx, filepath.Join(path, "logic"), manifest)
}

type scheduledApproval struct {
	fingerprint string
	authorized  func() bool
}

func (l Library) ExecuteScheduled(ctx context.Context, name, fingerprint string, args map[string]any, authorized func() bool) (string, error) {
	if authorized == nil || !authorized() {
		return "", invalid()
	}
	path, err := l.dir(false, name)
	if err != nil {
		return "", err
	}
	manifest, err := parseManifest(path)
	if err != nil || !manifest.Passed {
		return "", invalid()
	}
	filter, err := l.Keys.ManagedSecretFilter(l.Team)
	if err != nil {
		return "", err
	}
	return l.run(ctx, path, manifest, args, false, filter, scheduledApproval{fingerprint, authorized})
}
