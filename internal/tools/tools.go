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

package tools

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/publichttp"
	"golang.org/x/net/html"
	"websearch"
	"websearch/provider"
	"websearch/provider/errs"
)

var (
	searchMu         sync.Mutex
	lastSearchTime   float64
	b64JunkRe        = regexp.MustCompile(`[A-Za-z0-9+/=]{100,}`)
	promptRefRe      = regexp.MustCompile(`(?s:` + pathPasteOpen + `(.*?)` + pathPasteClose + `)|(^|\s)&("[^"\r\n]+"|'[^'\r\n]+'|(?:\\ |\S)+)`)
	protectedPasteRe = regexp.MustCompile(`(?s)<!--\s*FEDLITE_PASTE\b[^>]*-->[\s\S]*?<!--\s*/FEDLITE_PASTE\s*-->|\[ImageBase64:\s*[^\]]+\]`)
)

func GetSafePath(workspaceDir, targetPath string) (absPath string, relPath string, err error) {
	baseAbs, err := filepath.Abs(workspaceDir)
	if err != nil {
		return "", "", err
	}
	var resolved string
	if filepath.IsAbs(targetPath) {
		resolved = filepath.Clean(targetPath)
	} else {
		resolved = filepath.Clean(filepath.Join(baseAbs, targetPath))
	}
	rel, err := filepath.Rel(baseAbs, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", errors.New("Security Violation: Path is outside the allowed directory. Access Denied.")
	}
	// Some media decoders need a pathname. Reject escaping links, including
	// dangling links in paths that a caller intends to create.
	root, err := os.OpenRoot(baseAbs)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	for name := rel; name != "."; name = filepath.Dir(name) {
		_, err = root.Stat(name)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", err
		}
		if st, e := root.Lstat(name); e == nil && st.Mode()&os.ModeSymlink != 0 {
			return "", "", os.ErrPermission
		}
	}
	return resolved, rel, nil
}

func FormatNumberedLines(lines []string, startLineNum int, totalLines int) string {
	if len(lines) == 0 {
		return ""
	}
	maxLine := startLineNum + len(lines) - 1
	if totalLines > maxLine {
		maxLine = totalLines
	}
	width := len(fmt.Sprintf("%d", maxLine))
	var out []string
	for i, line := range lines {
		clean := strings.TrimRight(line, "\r\n")
		out = append(out, fmt.Sprintf("%*d: %s", width, startLineNum+i, clean))
	}
	return strings.Join(out, "\n")
}

var (
	ampersandImageExts = map[string]bool{
		".jpg": true, ".jpeg": true, ".jfif": true, ".jpe": true, ".jif": true,
		".png": true, ".gif": true, ".webp": true, ".bmp": true, ".heic": true, ".heif": true,
	}
	ampersandIgnoreDirs = map[string]bool{
		".git": true, "node_modules": true, "__pycache__": true,
		"venv": true, ".venv": true, ".federate_worktrees": true, ".fedlite_worktrees": true, ".federaide_worktrees": true,
	}
)

// ExpandAmpersandRefsContext expands &file and &folder tokens inside the workspace.
// Single text files use numbered lines; image files attach via [Attached Image: ...];
// folders recursively attach UTF-8 text with `--- relpath ---` headers within a byte budget.
func ExpandAmpersandRefsContext(ctx context.Context, workspaceDir, prompt string, logFn func(string)) string {
	expanded, _ := expandPromptReferences(ctx, workspaceDir, prompt, logFn, false)
	return expanded
}

// ExpandPromptWithDisplay also provides a display copy when a media reference
// changes what the user should see. The outgoing prompt keeps cached PNG paths
// until the model client encodes them as base64.
func ExpandPromptWithDisplay(ctx context.Context, workspaceDir, prompt string, logFn func(string)) (string, string) {
	return expandPromptReferences(ctx, workspaceDir, prompt, logFn, true)
}

// Stream numbered rows into the budget without allocating a slice per line.
// A final newline terminates the last row rather than adding an empty row.
func numberedAttachment(data []byte, maxLines, budget int) (string, int, bool) {
	data = bytes.TrimSuffix(data, []byte("\n"))
	total := bytes.Count(data, []byte("\n")) + 1
	n := total
	if maxLines > 0 {
		n = min(n, maxLines)
	}
	width := len(strconv.Itoa(n))
	var out strings.Builder
	for i := 1; i <= n; i++ {
		line, rest, _ := bytes.Cut(data, []byte("\n"))
		data = rest
		line = bytes.TrimRight(line, "\r")
		remaining := budget - out.Len() - width - 2
		if i > 1 {
			remaining--
		}
		if remaining < 0 {
			return out.String(), i - 1, true
		}
		if i > 1 {
			out.WriteByte('\n')
		}
		fmt.Fprintf(&out, "%*d: ", width, i)
		if len(line) > remaining {
			for remaining > 0 && !utf8.RuneStart(line[remaining]) {
				remaining--
			}
			out.Write(line[:remaining])
			return out.String(), i, true
		}
		out.Write(line)
	}
	return out.String(), n, n < total
}

func expandPromptReferences(ctx context.Context, workspaceDir, prompt string, logFn func(string), withDisplay bool) (string, string) {
	if !HasPromptReferences(prompt) {
		return prompt, ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	original := prompt
	if videoEnabled() {
		if ctx.Value(videoInputKey{}) == nil {
			ctx = WithVideoInput(ctx, nil)
		}
		prompt = wrapPlainTimedPaths(workspaceDir, prompt)
	}
	locs := promptRefRe.FindAllStringSubmatchIndex(prompt, -1)
	if len(locs) == 0 {
		return prompt + renderVideoLinks(ctx, original, logFn), ""
	}

	protectedRanges := protectedPasteRe.FindAllStringIndex(prompt, -1)
	inProtected := func(pos int) bool {
		for _, r := range protectedRanges {
			if pos >= r[0] && pos < r[1] {
				return true
			}
		}
		return false
	}

	lowMem := lowMemoryPDF.Load()
	limits := config.LoadGlobalSettings().AttachmentLimits.Effective(lowMem)
	textBudget, maxLines := limits.AttachmentMaxKB*1024, limits.AttachmentMaxLines
	mediaRemaining := 6
	var out, display strings.Builder
	cursor, displayCursor := 0, 0
	replaceDisplay := func(start, end int, replacement string) {
		if withDisplay {
			display.WriteString(prompt[displayCursor:start])
			display.WriteString(replacement)
			displayCursor = end
		}
	}
	for _, m := range locs {
		if ctx != nil && ctx.Err() != nil {
			return prompt, ""
		}
		out.WriteString(prompt[cursor:m[0]])
		cursor = m[1]
		if m[2] >= 0 {
			if inProtected(m[0]) {
				out.WriteString(prompt[m[0]:m[1]])
				continue
			}
			attachment, visible := renderPathPaste(ctx, workspaceDir, prompt[m[2]:m[3]], &mediaRemaining, logFn)
			out.WriteString(attachment)
			replaceDisplay(m[0], m[1], visible)
			continue
		}
		if inProtected(m[6]) {
			out.WriteString(prompt[m[0]:m[1]])
			continue
		}

		fullMatch := prompt[m[0]:m[1]]
		leadingWS := prompt[m[4]:m[5]]
		rawTok := prompt[m[6]:m[7]]
		rawPath := unquoteMediaPath(strings.ReplaceAll(rawTok, `\ `, " "))
		if rawPath == "" || strings.HasPrefix(rawPath, "&") {
			out.WriteString(fullMatch)
			continue
		}

		safePath, dispPath, err := GetSafePath(workspaceDir, rawPath)
		suffix := ""
		var info os.FileInfo
		if err == nil {
			info, err = os.Stat(safePath)
		}
		if err != nil {
			trimmed := strings.TrimRight(rawPath, ",.:;!?)]}")
			if trimmed != "" && trimmed != rawPath {
				if sp, dp, sErr := GetSafePath(workspaceDir, trimmed); sErr == nil {
					if st, stErr := os.Stat(sp); stErr == nil {
						safePath, dispPath, info, err = sp, dp, st, nil
						suffix = rawPath[len(trimmed):]
					}
				}
			}
		}
		if err != nil {
			if logFn != nil {
				logFn(fmt.Sprintf("Path not found or denied for &%s: %v", rawPath, err))
			}
			out.WriteString(fullMatch)
			continue
		}

		slashDisp := filepath.ToSlash(dispPath)
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				out.WriteString(fullMatch)
				continue
			}
			if isAttachmentMedia(safePath) {
				if videoEnabled() && (isTimedMedia(safePath) || strings.EqualFold(filepath.Ext(safePath), ".gif")) {
					if _, ok := workspaceMediaPath(workspaceDir, safePath); !ok {
						out.WriteString(fullMatch)
						continue
					}
				}
				out.WriteString(leadingWS)
				attachment, attached := renderPromptMedia(ctx, safePath, slashDisp, &mediaRemaining, logFn)
				if attached {
					out.WriteString(attachment)
					out.WriteString(suffix)
					replaceDisplay(m[5], m[1]-len(suffix), mediaPasteLabel(safePath))
				} else {
					out.WriteString(strings.TrimPrefix(fullMatch, leadingWS))
					if attachment != "" {
						out.WriteByte('\n')
						out.WriteString(attachment)
					}
				}
				continue
			}
			if textBudget <= 0 {
				if logFn != nil {
					logFn(i18n.Tf("attachment_budget_reached", "Attachment limit reached: %s", slashDisp))
				}
				out.WriteString(leadingWS + fmt.Sprintf("[Attachment limit reached: %s]", slashDisp) + suffix)
				continue
			}
			var data []byte
			var clipped bool
			var rErr error
			if officeExt(dispPath) != "" {
				preview := readOffice(ctx, workspaceDir, officeJob{Path: dispPath})
				clipped = len(preview) > textBudget
				data = []byte(strings.ToValidUTF8(preview[:min(len(preview), textBudget)], ""))
			} else {
				data, clipped, rErr = readTextPrefix(workspaceDir, dispPath, textBudget)
			}
			if rErr != nil {
				if logFn != nil {
					logFn(fmt.Sprintf("Failed to read %s: %v", slashDisp, rErr))
				}
				out.WriteString(fullMatch)
				continue
			}
			numbered, count, shortened := numberedAttachment(data, maxLines, textBudget)
			clipped = clipped || shortened
			textBudget = max(0, textBudget-len(numbered)-len(slashDisp)-1)
			if clipped {
				if logFn != nil {
					logFn(i18n.Tf("attachment_truncated", "Attachment truncated: %s", slashDisp))
				}
				numbered += "\n... (Attachment truncated. Use read to inspect more lines.)"
			}
			if logFn != nil {
				logFn(i18n.Tf("log_attached_file", "Attached file '%s' (%d lines)", slashDisp, count))
			}
			out.WriteString(leadingWS + fmt.Sprintf("\n<!-- FEDLITE_ATTACH_FILE path=%q lines=%d -->\n--- Content of %s ---\n%s\n--- End of %s ---\n<!-- /FEDLITE_ATTACH_FILE -->\n", slashDisp, count, slashDisp, numbered, slashDisp) + suffix)
			continue
		}

		if textBudget <= 0 {
			if logFn != nil {
				logFn(i18n.Tf("attachment_budget_reached", "Attachment limit reached: %s", slashDisp))
			}
			out.WriteString(leadingWS + fmt.Sprintf("[Attachment limit reached: %s]", slashDisp) + suffix)
			continue
		}
		folder, err := readTextFolder(ctx, safePath, false, lowMem, min(textBudget, limits.AttachmentFolderMaxKB*1024))
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return prompt, ""
			}
			if logFn != nil {
				logFn(fmt.Sprintf("Failed to read %s: %v", slashDisp, err))
			}
			out.WriteString(fullMatch)
			continue
		}
		if len(folder.names) == 0 && folder.skipped == 0 && !folder.incomplete {
			if logFn != nil {
				logFn("No decodable text files found in " + slashDisp)
			}
			out.WriteString(leadingWS + fmt.Sprintf("[No readable text files in %s]", slashDisp) + suffix)
			continue
		}
		if logFn != nil && (folder.skipped > 0 || folder.incomplete) {
			logFn(i18n.Tf("attachment_folder_partial", "Folder attachment incomplete: %s", slashDisp))
		}
		preview := strings.Join(folder.names[:min(6, len(folder.names))], ", ")
		if len(folder.names) > 6 {
			preview += fmt.Sprintf(", +%d more", len(folder.names)-6)
		}
		if logFn != nil {
			logFn(i18n.Tf("log_attached_dir", "Attached %d text file(s) from '%s': %s", len(folder.names), slashDisp, preview))
		}
		textBudget = max(0, textBudget-len(folder.text)-len(slashDisp)-1)
		out.WriteString(leadingWS)
		fmt.Fprintf(&out, "\n<!-- FEDLITE_ATTACH_DIR path=%q count=%d files=%q -->\n%s", slashDisp, len(folder.names), preview, folder.text)
		out.WriteString(folder.omissionNote())
		out.WriteString("\n<!-- /FEDLITE_ATTACH_DIR -->\n" + suffix)
	}
	out.WriteString(prompt[cursor:])
	if displayCursor > 0 {
		display.WriteString(prompt[displayCursor:])
	}
	return out.String() + renderVideoLinks(ctx, original, logFn), display.String()
}

// --- save_file & edit_file ---

func SaveFile(workspaceDir, targetPath, content string, logFn func(string)) string {
	_, dispPath, err := GetSafePath(workspaceDir, targetPath)
	if err != nil {
		return fmt.Sprintf("Error saving file: %v", err)
	}

	if logFn != nil {
		logFn(i18n.Tf("log_saving_file", "Saving file: %s", dispPath))
	}
	if err := writeWorkspaceFile(workspaceDir, dispPath, content); err != nil {
		return fmt.Sprintf("Error saving file: %v", err)
	}
	return "Successfully saved " + dispPath
}

func ValidateEditFile(workspaceDir, targetPath, search string) (safePath, dispPath, content string, errMsg string) {
	if strings.TrimSpace(targetPath) == "" {
		return "", "", "", "Error editing file: No filepath provided."
	}
	sp, dp, err := GetSafePath(workspaceDir, targetPath)
	if err != nil {
		return "", "", "", fmt.Sprintf("Error editing file: %v", err)
	}
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return "", "", "", fmt.Sprintf("Error editing file: %v", err)
	}
	defer root.Close()
	raw, err := root.ReadFile(dp)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "", fmt.Sprintf("Error editing file: File '%s' does not exist.", dp)
		}
		return "", "", "", fmt.Sprintf("Error editing file: %v", err)
	}
	orig := string(raw)
	normOrig := strings.ReplaceAll(orig, "\r\n", "\n")
	normSearch := strings.ReplaceAll(search, "\r\n", "\n")
	if normSearch == "" {
		return "", "", "", "Error editing file: 'search' block cannot be empty."
	}
	count := strings.Count(normOrig, normSearch)
	if count == 0 {
		return "", "", "", fmt.Sprintf("Error editing file: No match found for the search block in '%s'. Please re-read the file to get exact indentation/content and retry.", dp)
	}
	if count > 1 {
		return "", "", "", fmt.Sprintf("Error editing file: Multiple matches (%d) found for the search block in '%s'. Please provide more surrounding context.", count, dp)
	}
	return sp, dp, orig, ""
}

func EditFile(workspaceDir, targetPath, search, replace string, logFn func(string)) string {
	_, dispPath, orig, errMsg := ValidateEditFile(workspaceDir, targetPath, search)
	if errMsg != "" {
		if strings.Contains(errMsg, "No match found") {
			return "Error: No match found"
		}
		if strings.Contains(errMsg, "Multiple matches") {
			return "Error: Multiple matches found, this is not allowed, be more specific"
		}
		return errMsg
	}
	if logFn != nil {
		logFn(i18n.Tf("log_editing_file", "Editing file: %s", dispPath))
	}

	var newContent string
	var matchIdx int
	if strings.Contains(orig, search) {
		matchIdx = strings.Index(orig, search)
		newContent = strings.Replace(orig, search, replace, 1)
	} else {
		normOrig := strings.ReplaceAll(orig, "\r\n", "\n")
		normSearch := strings.ReplaceAll(search, "\r\n", "\n")
		normReplace := strings.ReplaceAll(replace, "\r\n", "\n")
		matchIdx = strings.Index(normOrig, normSearch)
		newContent = strings.Replace(normOrig, normSearch, normReplace, 1)
	}

	if err := writeWorkspaceFile(workspaceDir, dispPath, newContent); err != nil {
		return fmt.Sprintf("Error editing file: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(newContent, "\n"), "\n")
	if newContent == "" {
		return fmt.Sprintf("Successfully edited %s (file is now empty).", dispPath)
	}
	totalLines := len(lines)
	startLineIdx := strings.Count(newContent[:matchIdx], "\n")
	repLines := strings.Split(replace, "\n")
	numReplaced := len(repLines)
	if numReplaced < 1 {
		numReplaced = 1
	}

	snippetStart := startLineIdx - 10
	if snippetStart < 0 {
		snippetStart = 0
	}
	snippetEnd := startLineIdx + numReplaced + 10
	if snippetEnd > totalLines {
		snippetEnd = totalLines
	}
	snippet := FormatNumberedLines(lines[snippetStart:snippetEnd], snippetStart+1, totalLines)
	return fmt.Sprintf("Successfully edited %s\n\nSnippet around edit:\n%s", dispPath, snippet)
}

// buildTerminalEnv injects the team defaultVenv into PATH/VIRTUAL_ENV if present.
func buildTerminalEnv(teamDir string) []string {
	env := os.Environ()
	defaultVenv := filepath.Join(teamDir, "defaultVenv")
	if info, err := os.Stat(defaultVenv); err == nil && info.IsDir() {
		binSub := "bin"
		windows := runtime.GOOS == "windows"
		if windows {
			binSub = "Scripts"
		}
		envKey := func(key string) string {
			if windows {
				return strings.ToUpper(key)
			}
			return key
		}
		venvBin := filepath.Join(defaultVenv, binSub)
		updated := make([]string, 0, len(env)+2)
		var hostVenv string
		for _, kv := range env {
			key, value, _ := strings.Cut(kv, "=")
			switch envKey(key) {
			case "VIRTUAL_ENV":
				hostVenv = value
				continue
			case "UV_ACTIVE":
				continue
			}
			updated = append(updated, kv)
		}
		for i, kv := range updated {
			key, curPath, _ := strings.Cut(kv, "=")
			if envKey(key) == "PATH" {
				parts := filepath.SplitList(curPath)
				var filtered []string
				hostBin := ""
				if hostVenv != "" {
					hostBin = filepath.Clean(filepath.Join(hostVenv, binSub))
				}
				for _, p := range parts {
					path := filepath.Clean(p)
					if hostBin != "" && (path == hostBin || windows && strings.EqualFold(path, hostBin)) {
						continue
					}
					filtered = append(filtered, p)
				}
				filtered = append([]string{venvBin}, filtered...)
				updated[i] = "PATH=" + strings.Join(filtered, string(os.PathListSeparator))
				break
			}
		}
		updated = append(updated, "VIRTUAL_ENV="+defaultVenv)
		env = updated
	}
	return env
}

// --- search_web ---

func searchStatePath() string {
	return filepath.Join(config.SysDir(), "search_state.json")
}

func loadLastSearchTime() float64 {
	raw, err := os.ReadFile(searchStatePath())
	if err != nil {
		return 0
	}
	var doc map[string]float64
	if json.Unmarshal(raw, &doc) == nil {
		return doc["last_search_time"]
	}
	return 0
}

func saveLastSearchTime(t float64) {
	b, _ := json.Marshal(map[string]float64{"last_search_time": t})
	_ = config.AtomicWriteFile(searchStatePath(), b, 0o644)
}

func searchPacingInterval(base float64) float64 {
	if base <= 0 {
		return 0
	}
	for {
		factor := 2*rand.Float64() - 1
		if factor > -1 && factor < 1 {
			return base + factor*(base/10)
		}
	}
}

func getSearchDelay() time.Duration {
	searchMu.Lock()
	defer searchMu.Unlock()

	now := float64(time.Now().UnixNano()) / 1e9
	if disk := loadLastSearchTime(); disk > lastSearchTime {
		lastSearchTime = disk
	}
	target := searchPacingInterval(config.LoadGlobalSettings().SearchPacingDelay)
	if now-lastSearchTime > target {
		lastSearchTime = now - target
	}
	elapsed := now - lastSearchTime
	sleepNeeded := 0.0
	if elapsed < target {
		sleepNeeded = target - elapsed
	}
	lastSearchTime = now + sleepNeeded
	saveLastSearchTime(lastSearchTime)
	return time.Duration(sleepNeeded * float64(time.Second))
}

type WebResult struct {
	Title   string
	Link    string
	Snippet string
}

func performDDGSearch(ctx context.Context, query string, limit int) ([]WebResult, error) {
	type ddgOut struct {
		results []WebResult
		err     error
	}
	ch := make(chan ddgOut, 1)
	go func() {
		var out ddgOut
		defer func() {
			if r := recover(); r != nil {
				out.err = errors.New("Web search temporarily unavailable")
				ch <- out
			}
		}()

		p := provider.NewUnofficialDuckDuckGo()
		web := websearch.New(p)
		results, err := web.Search(query, limit)
		if err != nil {
			var ipErr *errs.IPBannedError
			if errors.As(err, &ipErr) {
				out.err = errors.New("IP Banned")
				ch <- out
				return
			}
			out.err = err
			ch <- out
			return
		}
		for _, r := range results {
			out.results = append(out.results, WebResult{
				Title:   r.Title,
				Link:    r.Link.String(),
				Snippet: r.Description,
			})
		}
		ch <- out
	}()

	select {
	case <-ctx.Done():
		return nil, errors.New("Search aborted by user.")
	case res := <-ch:
		return res.results, res.err
	}
}

// SearchFailed identifies a search failure before the model or UI formats it.
func SearchFailed(result string) bool {
	result = strings.TrimSpace(result)
	return strings.HasPrefix(result, "Search failed:") || strings.HasPrefix(result, "Error:") ||
		strings.HasPrefix(result, "Error ")
}

func SearchWeb(ctx context.Context, query string, logFn func(string)) string {
	results, problem := SearchWebResults(ctx, query, logFn)
	if problem != "" {
		return problem
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Found %d web results for '%s':\n\n", len(results), query))
	for i, r := range results {
		title := r.Title
		if title == "" {
			title = "No title"
		}
		link := r.Link
		if link == "" {
			link = "No URL"
		}
		snip := r.Snippet
		if len(snip) > 250 {
			snip = snip[:250]
		}
		sb.WriteString(fmt.Sprintf("%d. **%s**\n   %s\n   %s...\n\n", i+1, title, link, snip))
	}
	return sb.String()
}

// SearchWebResults preserves provider URLs for research citations.
func SearchWebResults(ctx context.Context, query string, logFn func(string)) ([]WebResult, string) {
	if ctx.Err() != nil {
		return nil, "Search failed: aborted"
	}
	delay := getSearchDelay()
	if delay > 0 {
		if logFn != nil {
			logFn(fmt.Sprintf("Throttling search to prevent abuse (sleeping %ds)...", int(delay.Seconds())))
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, "Search failed: aborted by user"
		case <-t.C:
		}
	}
	if logFn != nil {
		logFn(fmt.Sprintf("Searching for: '%s'...", query))
	}

	gs := config.LoadGlobalSettings()
	maxResults := gs.MaxSearchResults
	if maxResults <= 0 {
		maxResults = 10
	}

	var results []WebResult
	if strings.EqualFold(gs.SearchProvider, "searxng") {
		baseURL := strings.TrimRight(gs.SearXNGURL, "/")
		if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
			baseURL = "http://" + baseURL
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/search?format=json&q="+url.QueryEscape(query), nil)
		if err != nil {
			return nil, fmt.Sprintf("Search failed: %v", err)
		}
		req.Header.Set("User-Agent", "FED-LITE/1.0")
		resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if err != nil {
			return nil, fmt.Sprintf("Search failed: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Sprintf("Search failed: HTTP %d", resp.StatusCode)
		}
		var sx struct {
			Results []struct {
				Title   string `json:"title"`
				URL     string `json:"url"`
				Link    string `json:"link"`
				Content string `json:"content"`
				Snippet string `json:"snippet"`
			} `json:"results"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&sx); err != nil {
			return nil, fmt.Sprintf("Search failed: %v", err)
		}
		for i, r := range sx.Results {
			if i >= maxResults {
				break
			}
			link := r.URL
			if link == "" {
				link = r.Link
			}
			snip := r.Content
			if snip == "" {
				snip = r.Snippet
			}
			results = append(results, WebResult{Title: r.Title, Link: link, Snippet: snip})
		}
	} else {
		var err error
		results, err = performDDGSearch(ctx, query, maxResults)
		if err != nil {
			return nil, fmt.Sprintf("Search failed: %v", err)
		}
	}

	if len(results) == 0 {
		return nil, fmt.Sprintf("No web results found for '%s'", query)
	}
	return results[:min(len(results), maxResults)], ""
}

// --- fetch_url ---

func FetchURL(ctx context.Context, rawURL string, logFn func(string)) string {
	return fetchURL(ctx, rawURL, logFn, true, nil)
}

func FetchScheduledURL(ctx context.Context, rawURL string) string {
	return fetchURL(ctx, rawURL, nil, false, nil)
}

func FetchScheduledPublicURL(ctx context.Context, rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.User != nil || u.Hostname() == "" ||
		!(u.Scheme == "http" && (u.Port() == "" || u.Port() == "80") ||
			u.Scheme == "https" && (u.Port() == "" || u.Port() == "443")) {
		return i18n.T("schedule_fetch_public_required", "Enter a public HTTP or HTTPS URL without credentials and with its standard port.")
	}
	dialer := &net.Dialer{Timeout: 12 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return publichttp.Dial(ctx, dialer, network, address)
		},
		TLSHandshakeTimeout: 10 * time.Second,
	}
	defer transport.CloseIdleConnections()
	return fetchURL(ctx, u.String(), nil, false, transport)
}

func fetchURL(ctx context.Context, rawURL string, logFn func(string), followRedirects bool, transport http.RoundTripper) string {
	if ctx.Err() != nil {
		return "Error fetching URL: aborted"
	}
	target := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = "https://" + target
	}
	if logFn != nil {
		logFn(i18n.Tf("log_fetching_url", "Fetching URL: %s", target))
	}

	gs := config.LoadGlobalSettings()
	timeout := time.Duration(gs.ScraperTimeout * float64(time.Second))
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	maxBytes := gs.ScraperMaxBytes
	if maxBytes <= 0 {
		maxBytes = 1000000
	}
	maxChars := gs.ScraperMaxTokens * 4
	if maxChars <= 0 {
		maxChars = 120000
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Sprintf("Error fetching URL: %v", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")

	client := &http.Client{Timeout: timeout, Transport: transport}
	if !followRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Sprintf("Error fetching URL: %v", err)
	}
	defer resp.Body.Close()
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("cf-mitigated")), "challenge") {
		return "Error fetching URL: " + i18n.T("fetch_browser_challenge",
			"The site returned a Cloudflare browser challenge. Open the page in a browser or provide an accessible copy.")
	}
	if resp.StatusCode >= 400 || !followRedirects && resp.StatusCode >= 300 {
		return fmt.Sprintf("Error fetching URL: HTTP %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return fmt.Sprintf("Error fetching URL: %v", err)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	rawText := string(bodyBytes)
	var out string
	headLower := strings.ToLower(rawText[:min(len(rawText), 2048)])
	if strings.Contains(ct, "html") || strings.Contains(headLower, "<html") || strings.Contains(headLower, "<!doctype") {
		out = htmlToMarkdown(rawText)
	} else {
		out = strings.TrimSpace(rawText)
	}
	if len(out) > maxChars {
		out = out[:maxChars] + "\n\n... (Content truncated) ..."
	}
	return out
}

func htmlToMarkdown(rawHTML string) string {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return strings.TrimSpace(rawHTML)
	}
	body := findElement(doc, "body")
	if body == nil {
		body = doc
	}
	var sb strings.Builder
	renderHTMLNode(&sb, body, false)
	text := regexp.MustCompile(`\n{3,}`).ReplaceAllString(sb.String(), "\n\n")
	return strings.TrimSpace(text)
}

func findElement(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func renderHTMLNode(sb *strings.Builder, n *html.Node, inPre bool) {
	if n.Type == html.TextNode {
		txt := n.Data
		if !inPre {
			txt = regexp.MustCompile(`[ \t\r\n]+`).ReplaceAllString(txt, " ")
		}
		sb.WriteString(txt)
		return
	}
	if n.Type != html.ElementNode && n.Type != html.DocumentNode {
		return
	}

	tag := strings.ToLower(n.Data)
	switch tag {
	case "script", "style", "noscript", "header", "footer", "nav", "aside", "svg", "iframe":
		return
	case "br":
		sb.WriteString("\n")
		return
	case "hr":
		sb.WriteString("\n---\n")
		return
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(tag[1] - '0')
		sb.WriteString("\n\n" + strings.Repeat("#", level) + " ")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, inPre)
		}
		sb.WriteString("\n\n")
		return
	case "td", "th":
		sb.WriteString(" ")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, inPre)
		}
		sb.WriteString(" |")
		return
	case "p", "div", "section", "article", "tr":
		sb.WriteString("\n")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, inPre)
		}
		sb.WriteString("\n")
		return
	case "li":
		sb.WriteString("\n- ")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, inPre)
		}
		return
	case "blockquote":
		sb.WriteString("\n> ")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, inPre)
		}
		sb.WriteString("\n")
		return
	case "pre":
		sb.WriteString("\n```\n")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, true)
		}
		sb.WriteString("\n```\n")
		return
	case "code":
		if !inPre {
			sb.WriteString("`")
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				renderHTMLNode(sb, c, true)
			}
			sb.WriteString("`")
			return
		}
	case "strong", "b":
		sb.WriteString("**")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, inPre)
		}
		sb.WriteString("**")
		return
	case "em", "i":
		sb.WriteString("*")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(sb, c, inPre)
		}
		sb.WriteString("*")
		return
	case "a":
		href := ""
		for _, a := range n.Attr {
			if strings.EqualFold(a.Key, "href") {
				href = strings.TrimSpace(a.Val)
				break
			}
		}
		var labelBuf strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderHTMLNode(&labelBuf, c, inPre)
		}
		label := strings.TrimSpace(labelBuf.String())
		if href != "" && label != "" {
			sb.WriteString(fmt.Sprintf("[%s](%s)", label, href))
		} else {
			sb.WriteString(label)
		}
		return
	}

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		renderHTMLNode(sb, c, inPre)
	}
}

// Keep creation and replacement inside the same root, even when an
// intermediate directory changes after validation.
func writeWorkspaceFile(workspace, name, content string) error {
	return writeWorkspaceStream(workspace, name, false, func(f *os.File) error { _, err := f.WriteString(content); return err })
}

func writeWorkspaceStream(workspace, name string, createOnly bool, write func(*os.File) error) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	mode := os.FileMode(0644)
	info, err := root.Lstat(name)
	if err == nil {
		if createOnly {
			return os.ErrExist
		}
		if !info.Mode().IsRegular() {
			return os.ErrPermission
		}
		// Preserve the original access check even in a writable directory.
		check, err := root.OpenFile(name, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if err := check.Close(); err != nil {
			return err
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp := filepath.Join(dir, ".federaide-"+cryptorand.Text())
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	err = write(file)
	if err == nil && info != nil {
		err = file.Chmod(mode)
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if createOnly {
		return root.Link(tmp, name)
	}
	return root.Rename(tmp, name)
}
