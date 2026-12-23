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

package tui

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/tools"
)

var (
	pasteTokenRe       = regexp.MustCompile(`(?:\[(\d+) characters pasted\]|\[image pasted\])`)
	pasteTokenEndRe    = regexp.MustCompile(`(?:\[(\d+) characters pasted\]|\[image pasted\])$`)
	pastedDataImgURIRe = regexp.MustCompile(`^data:(image/[a-zA-Z0-9+.-]+);base64,([A-Za-z0-9+/=\r\n\s]+)$`)
)

type pasteBlock struct {
	count   int
	isImage bool
	mime    string
	content string
}

func normalizePastedText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func (m *Model) cursorByteOffset() int {
	val := m.input.Value()
	if val == "" {
		return 0
	}
	lines := strings.Split(val, "\n")
	curLine := m.input.Line()
	if curLine < 0 {
		curLine = 0
	}
	if curLine > len(lines) {
		curLine = len(lines)
	}
	off := 0
	for i := 0; i < curLine && i < len(lines); i++ {
		off += len(lines[i]) + 1
	}
	if curLine < len(lines) {
		li := m.input.LineInfo()
		lineRunes := []rune(lines[curLine])
		approxRunes := li.StartColumn + li.CharOffset
		if approxRunes < 0 {
			approxRunes = 0
		}
		if approxRunes > len(lineRunes) {
			approxRunes = len(lineRunes)
		}
		off += len(string(lineRunes[:approxRunes]))
	}
	if off > len(val) {
		off = len(val)
	}
	return off
}

type pasteKey struct {
	isImage bool
	count   int
}

func reconcilePastedBlocks(val string, blocks []pasteBlock) []pasteBlock {
	if len(blocks) == 0 {
		return nil
	}
	countsInText := map[pasteKey]int{}
	for _, sm := range pasteTokenRe.FindAllStringSubmatch(val, -1) {
		if sm[1] == "" {
			countsInText[pasteKey{isImage: true}]++
		} else if n, err := strconv.Atoi(sm[1]); err == nil {
			countsInText[pasteKey{count: n}]++
		}
	}
	kept := make([]pasteBlock, 0, len(blocks))
	used := map[pasteKey]int{}
	for _, b := range blocks {
		k := pasteKey{isImage: b.isImage, count: b.count}
		if b.isImage {
			k.count = 0
		}
		if used[k] < countsInText[k] {
			kept = append(kept, b)
			used[k]++
		}
	}
	return kept
}

func (m *Model) insertPasteEntry(label string, blk pasteBlock) {
	m.histIdx = -1
	m.pastedBlocks = reconcilePastedBlocks(m.input.Value(), m.pastedBlocks)

	val := m.input.Value()
	curByte := m.cursorByteOffset()
	before := val[:curByte]
	insertAt := len(pasteTokenRe.FindAllStringIndex(before, -1))
	if insertAt > len(m.pastedBlocks) {
		insertAt = len(m.pastedBlocks)
	}

	m.pastedBlocks = append(m.pastedBlocks, pasteBlock{})
	copy(m.pastedBlocks[insertAt+1:], m.pastedBlocks[insertAt:])
	m.pastedBlocks[insertAt] = blk

	m.input.SetHeight(5)
	m.input.InsertString(label)
	m.updateCompletions()
	m.syncLayout()
}

func (m *Model) insertPastedBlock(pasted string) {
	if pasted == "" {
		return
	}
	count := utf8.RuneCountInString(pasted)
	label := fmt.Sprintf("[%d characters pasted]", count)
	m.insertPasteEntry(label, pasteBlock{count: count, content: pasted})
}

func (m *Model) insertPastedImage(mimeType string, rawBytes []byte) {
	if len(rawBytes) == 0 {
		return
	}
	if mimeType == "" {
		mimeType = "image/png"
	}
	dataURI := fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(rawBytes))
	m.insertPasteEntry("[image pasted]", pasteBlock{isImage: true, mime: mimeType, content: dataURI})
}

func (m *Model) tryInsertDataImageURI(pasted string) bool {
	trimmed := strings.TrimSpace(pasted)
	mm := pastedDataImgURIRe.FindStringSubmatch(trimmed)
	if len(mm) != 3 {
		return false
	}
	b64 := strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(mm[2])
	dec, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(dec) == 0 {
		return false
	}
	m.insertPastedImage(strings.ToLower(mm[1]), dec)
	return true
}

func expandPastedBlocks(raw string, blocks []pasteBlock, plain bool) string {
	if len(blocks) == 0 {
		return raw
	}
	locs := pasteTokenRe.FindAllStringSubmatchIndex(raw, -1)
	if len(locs) == 0 {
		return raw
	}

	isSlash := strings.HasPrefix(strings.TrimSpace(raw), "/") && !strings.Contains(raw, "\n")
	used := make([]bool, len(blocks))
	var out strings.Builder
	cursor := 0
	lastResolvedEnd := -1
	lastResolvedWasImage := false
	lastResolvedContent := ""

	for _, loc := range locs {
		start, end := loc[0], loc[1]
		isImg := loc[2] < 0
		n := 0
		if !isImg {
			var err error
			n, err = strconv.Atoi(raw[loc[2]:loc[3]])
			if err != nil {
				continue
			}
		}
		matchedIdx := -1
		for i, b := range blocks {
			if used[i] {
				continue
			}
			if isImg && b.isImage {
				matchedIdx = i
				break
			}
			if !isImg && !b.isImage && b.count == n {
				matchedIdx = i
				break
			}
		}
		if matchedIdx == -1 {
			out.WriteString(raw[cursor:end])
			cursor = end
			lastResolvedEnd = -1
			continue
		}

		used[matchedIdx] = true
		blk := blocks[matchedIdx]
		out.WriteString(raw[cursor:start])
		if lastResolvedEnd == start {
			if blk.isImage || lastResolvedWasImage || (!strings.HasSuffix(lastResolvedContent, "\n") && !strings.HasPrefix(blk.content, "\n")) {
				out.WriteByte('\n')
			}
		}
		if blk.isImage {
			out.WriteString(fmt.Sprintf("[ImageBase64: %s]", blk.content))
		} else if plain || isSlash {
			out.WriteString(blk.content)
		} else if marked, ok := tools.WrapMediaPathPaste(blk.content); ok {
			out.WriteString(marked)
		} else {
			label := fmt.Sprintf("[%d characters pasted]", blk.count)
			out.WriteString(fmt.Sprintf("<!-- FEDLITE_PASTE label=%q -->%s<!-- /FEDLITE_PASTE -->", label, blk.content))
		}
		lastResolvedEnd = end
		lastResolvedWasImage = blk.isImage
		lastResolvedContent = blk.content
		cursor = end
	}
	out.WriteString(raw[cursor:])
	return out.String()
}
