package contractor

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var transcriptSessionID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// LocalTranscriptTimes stats matching filenames in the harness's own storage.
func LocalTranscriptTimes(ctx context.Context, format string, threads []Thread) map[Thread]time.Time {
	type store struct {
		subdir string
		depth  int
	}
	var env, homeDir string
	var stores []store
	switch format {
	case "codex-app-server":
		env, homeDir = "CODEX_HOME", ".codex"
		stores = []store{{"sessions", 3}, {"archived_sessions", 0}}
	case "claude-cli":
		env, homeDir = "CLAUDE_CONFIG_DIR", ".claude"
		stores = []store{{"projects", 1}}
	default:
		return nil
	}
	if len(threads) == 0 {
		return nil
	}
	home := os.Getenv(env)
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		home = filepath.Join(userHome, homeDir)
	}
	groups := make(map[string][]Thread)
	for _, thread := range threads {
		if transcriptSessionID.MatchString(thread.SessionID) {
			base := home
			if !filepath.IsAbs(base) {
				if !filepath.IsAbs(thread.Folder) {
					continue
				}
				base = filepath.Join(thread.Folder, base)
			}
			groups[base] = append(groups[base], thread)
		}
	}
	result := make(map[Thread]time.Time)
	// Read directory entries in batches to keep large histories cheap on iSH.
	budget := 50000
	for base, group := range groups {
		wanted := make(map[string][]Thread, len(group))
		for _, thread := range group {
			id := strings.ToLower(thread.SessionID)
			wanted[id] = append(wanted[id], thread)
		}
		for _, location := range stores {
			if ctx.Err() != nil || budget == 0 {
				break
			}
			root, err := os.OpenRoot(filepath.Join(base, location.subdir))
			if err != nil {
				continue
			}
			scanTranscriptDir(ctx, root, ".", location.depth, &budget, format, wanted, result)
			_ = root.Close()
		}
	}
	return result
}

func scanTranscriptDir(ctx context.Context, root *os.Root, dir string, depth int, budget *int, format string,
	wanted map[string][]Thread, result map[Thread]time.Time) {
	f, err := root.Open(dir)
	if err != nil {
		return
	}
	defer f.Close()
	for *budget > 0 && ctx.Err() == nil {
		entries, readErr := f.ReadDir(min(128, *budget))
		*budget -= len(entries)
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			if entry.IsDir() {
				if depth > 0 && *budget > 0 {
					scanTranscriptDir(ctx, root, filepath.Join(dir, entry.Name()), depth-1, budget, format, wanted, result)
				}
				continue
			}
			id := transcriptID(format, entry.Name())
			if len(wanted[id]) == 0 {
				continue
			}
			info, err := root.Lstat(filepath.Join(dir, entry.Name()))
			if err != nil || !info.Mode().IsRegular() || info.ModTime().IsZero() {
				continue
			}
			for _, thread := range wanted[id] {
				if info.ModTime().After(result[thread]) {
					result[thread] = info.ModTime()
				}
			}
		}
		if readErr != nil || len(entries) == 0 {
			return
		}
	}
}

func transcriptID(format, name string) string {
	if format == "codex-app-server" {
		name = strings.TrimSuffix(name, ".zst")
	}
	stem, ok := strings.CutSuffix(name, ".jsonl")
	if !ok {
		return ""
	}
	if format == "codex-app-server" {
		// A reverted Codex thread keeps its ID and appends a rollout ID.
		if base, rollout, found := strings.Cut(stem, "_"); found && transcriptSessionID.MatchString(rollout) {
			stem = base
		}
		if !strings.HasPrefix(stem, "rollout-") || len(stem) <= len("rollout-")+36 || stem[len(stem)-37] != '-' {
			return ""
		}
		stem = stem[len(stem)-36:]
	}
	return strings.ToLower(stem)
}
