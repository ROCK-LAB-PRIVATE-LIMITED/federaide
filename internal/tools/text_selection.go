package tools

import (
	"context"
	"fmt"
	"github.com/rock-lab/fedlite/internal/config"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type TextSelection struct {
	Text    string
	Files   int
	Limited bool
	media   []selectionMedia
}

type selectionMedia struct{ path, name string }

type selectionChunk struct {
	start, end int
	order      []string
}

// CollectTextSelection bundles marked files using headers relative to their common directory. Directory marks
// apply recursively, and selected can exclude a subtree or individual file.
func CollectTextSelection(ctx context.Context, base string, roots []string, selected func(string) bool, lowMem, forward bool) (TextSelection, error) {
	base = selectionBase(base, roots)
	var result TextSelection
	var out strings.Builder
	var chunks []selectionChunk
	seen := make(map[string]bool)
	limits := config.LoadGlobalSettings().IDELimits
	budget := config.SelectionCopy.Value(limits, lowMem)
	if forward {
		budget = config.SelectionForward.Value(limits, lowMem)
	}
	entryLimit := config.SelectionEntries.Value(limits, lowMem)
	remaining, inspected := budget, 0
	walk := filepath.WalkDir
	if lowMem {
		walk = walkTextFolderInBatches
	}
	for _, root := range roots {
		chunkStart := len(chunks)
		// Explicit directory symlinks are resolved once. The walk still won't
		// follow directory symlinks encountered beneath the selected root.
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return result, err
		}
		err = walk(realRoot, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			inspected++
			if lowMem && inspected%64 == 0 {
				runtime.Gosched()
			}
			if inspected > entryLimit {
				result.Limited = true
				return fs.SkipAll
			}
			if walkErr != nil {
				if path == realRoot {
					return walkErr
				}
				return nil
			}
			rel, err := filepath.Rel(realRoot, path)
			if err != nil {
				return err
			}
			displayPath := filepath.Join(root, rel)
			if entry.IsDir() {
				if !selected(displayPath) || (path != realRoot && ampersandIgnoreDirs[entry.Name()]) {
					return fs.SkipDir
				}
				return nil
			}
			if !selected(displayPath) {
				return nil
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil || seen[resolved] {
				return nil
			}
			name, err := filepath.Rel(base, displayPath)
			if err != nil || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
				name = filepath.Base(displayPath)
			}
			name = filepath.ToSlash(name)
			header := fmt.Sprintf("--- %s ---", name)
			limit := budget - out.Len() - 2*len(chunks) - len(header) - 3
			if limit < 0 {
				result.Limited = true
				return fs.SkipAll
			}
			media := isAttachmentMedia(displayPath)
			var data []byte
			if media {
				if forward {
					result.media = append(result.media, selectionMedia{path: displayPath, name: name})
				}
			} else if info.Size() > int64(limit) || (lowMem && info.Size() > int64(remaining)) {
				result.Limited = true
				if forward {
					return nil
				}
			} else {
				if lowMem {
					remaining -= int(info.Size())
				}
				var clipped bool
				if !lowMem && !forward && info.Size() > 2<<20 {
					// Validate large files incrementally so a binary can be rejected early.
					data, _, _, clipped, err = readTextRange(ctx, filepath.Dir(path), filepath.Base(path), 1, math.MaxInt, limit, false)
				} else {
					data, clipped, err = readTextPrefix(filepath.Dir(path), filepath.Base(path), limit)
				}
				if err != nil || clipped {
					result.Limited = result.Limited || clipped
					if forward {
						return nil
					}
					data = nil
				}
			}
			start := out.Len()
			out.WriteString(header)
			if data != nil {
				out.WriteByte('\n')
				out.Write(data)
			}
			// In the reference, each directory's files precede its subdirectories.
			// The empty component sorts a file before any child directory.
			parent := filepath.Dir(rel)
			order := []string{"", filepath.Base(displayPath)}
			if parent != "." {
				order = append(strings.Split(filepath.ToSlash(parent), "/"), order...)
			}
			chunks = append(chunks, selectionChunk{start: start, end: out.Len(), order: order})
			seen[resolved] = true
			result.Files++
			if out.Len() >= budget {
				result.Limited = true
				return fs.SkipAll
			}
			return nil
		})
		if err != nil {
			return result, err
		}
		slices.SortStableFunc(chunks[chunkStart:], func(a, b selectionChunk) int {
			return slices.Compare(a.order, b.order)
		})
		if inspected > entryLimit || out.Len() >= budget {
			break
		}
	}
	data := out.String()
	var ordered strings.Builder
	ordered.Grow(len(data) + 2*max(0, len(chunks)-1))
	for i, chunk := range chunks {
		if i != 0 {
			ordered.WriteString("\n\n")
		}
		ordered.WriteString(data[chunk.start:chunk.end])
	}
	result.Text = ordered.String()
	return result, ctx.Err()
}

// selectionBase matches the reference browser: file anchors are their parent
// directories and directory anchors are the directories themselves.
func selectionBase(fallback string, roots []string) string {
	var base string
	for _, root := range roots {
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			root = filepath.Dir(root)
		}
		if base == "" {
			base = root
			continue
		}
		for {
			rel, err := filepath.Rel(base, root)
			if err != nil {
				return fallback
			}
			if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				break
			}
			base = filepath.Dir(base)
		}
	}
	return base
}

func (s TextSelection) RenderMedia(ctx context.Context, logFn func(string)) string {
	var out strings.Builder
	remaining := 6
	for _, media := range s.media {
		if ctx.Err() != nil {
			break
		}
		name := strings.NewReplacer("[", "(", "\n", " ", "\r", " ").Replace(media.name)
		attachment, _ := renderPromptMedia(ctx, media.path, name, &remaining, logFn)
		out.WriteString("\n")
		if attachment == "" {
			fmt.Fprintf(&out, "Unable to render PDF %q.\n", name)
		} else {
			fmt.Fprintf(&out, "Media from %q:\n%s\n", name, attachment)
		}
	}
	return out.String()
}
