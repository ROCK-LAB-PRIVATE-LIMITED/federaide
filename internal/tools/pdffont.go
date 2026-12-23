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
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/publichttp"
)

type fontFaceSpec struct {
	family       string
	src          string
	bold         bool
	italic       bool
	isLatin      bool
	unicodeRange string
}

type parsedTTF struct {
	psName  string
	raw     []byte
	widths  [224]uint16 // WinAnsi 32..255 in 1000-em units
	ascent  int
	descent int
	capH    int
	bbox    [4]int
}

var winAnsiToUnicodeMap = map[byte]rune{
	0x80: '€', 0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…',
	0x86: '†', 0x87: '‡', 0x88: 'ˆ', 0x89: '‰', 0x8a: 'Š',
	0x8b: '‹', 0x8c: 'Œ', 0x8e: 'Ž', 0x91: '‘', 0x92: '’',
	0x93: '“', 0x94: '”', 0x95: '•', 0x96: '–', 0x97: '—',
	0x98: '˜', 0x99: '™', 0x9a: 'š', 0x9b: '›', 0x9c: 'œ',
	0x9e: 'ž', 0x9f: 'Ÿ',
}

func winAnsiByteToRune(b byte) rune {
	if r, ok := winAnsiToUnicodeMap[b]; ok {
		return r
	}
	return rune(b)
}

// decodeWOFF1 converts a WOFF1 ("wOFF") container into a standard SFNT (.ttf) in pure Go stdlib.
func decodeWOFF1(woff []byte) ([]byte, error) {
	if len(woff) < 44 || string(woff[0:4]) != "wOFF" {
		return nil, fmt.Errorf("not a WOFF1 file")
	}
	flavor := binary.BigEndian.Uint32(woff[4:8])
	if flavor != 0x00010000 && string(woff[4:8]) != "true" {
		return nil, fmt.Errorf("unsupported WOFF1 flavor 0x%08x (CFF/OTF not supported; need TrueType outlines)", flavor)
	}
	numTables := int(binary.BigEndian.Uint16(woff[12:14]))
	if numTables <= 0 || len(woff) < 44+numTables*20 {
		return nil, fmt.Errorf("truncated WOFF1 table directory")
	}

	type woffRec struct {
		tag      [4]byte
		offset   uint32
		compLen  uint32
		origLen  uint32
		checksum uint32
		data     []byte
	}
	recs := make([]woffRec, numTables)
	totalSize := uint64(12 + numTables*16)
	for i := 0; i < numTables; i++ {
		b := 44 + i*20
		copy(recs[i].tag[:], woff[b:b+4])
		recs[i].offset = binary.BigEndian.Uint32(woff[b+4 : b+8])
		recs[i].compLen = binary.BigEndian.Uint32(woff[b+8 : b+12])
		recs[i].origLen = binary.BigEndian.Uint32(woff[b+12 : b+16])
		recs[i].checksum = binary.BigEndian.Uint32(woff[b+16 : b+20])

		if uint64(recs[i].offset)+uint64(recs[i].compLen) > uint64(len(woff)) {
			return nil, fmt.Errorf("WOFF1 table out of bounds")
		}
		totalSize += (uint64(recs[i].origLen) + 3) &^ 3
		if totalSize > maxPDFFontBytes {
			return nil, fmt.Errorf("decoded WOFF1 exceeds %d MiB", maxPDFFontBytes>>20)
		}
		rawSlice := woff[recs[i].offset : recs[i].offset+recs[i].compLen]
		if recs[i].compLen < recs[i].origLen {
			zr, err := zlib.NewReader(bytes.NewReader(rawSlice))
			if err != nil {
				return nil, fmt.Errorf("WOFF1 zlib open: %w", err)
			}
			out, rErr := io.ReadAll(io.LimitReader(zr, int64(recs[i].origLen)+1))
			_ = zr.Close()
			if rErr != nil || uint32(len(out)) != recs[i].origLen {
				return nil, fmt.Errorf("WOFF1 zlib decode mismatch")
			}
			recs[i].data = out
		} else {
			recs[i].data = rawSlice
		}
	}

	maxPow2 := 1
	entrySel := 0
	for maxPow2*2 <= numTables {
		maxPow2 *= 2
		entrySel++
	}
	searchRange := maxPow2 * 16
	rangeShift := numTables*16 - searchRange

	var out bytes.Buffer
	var hdr [12]byte
	binary.BigEndian.PutUint32(hdr[0:4], flavor)
	binary.BigEndian.PutUint16(hdr[4:6], uint16(numTables))
	binary.BigEndian.PutUint16(hdr[6:8], uint16(searchRange))
	binary.BigEndian.PutUint16(hdr[8:10], uint16(entrySel))
	binary.BigEndian.PutUint16(hdr[10:12], uint16(rangeShift))
	out.Write(hdr[:])

	curOff := uint32(12 + numTables*16)
	for i := range recs {
		var rec [16]byte
		copy(rec[0:4], recs[i].tag[:])
		binary.BigEndian.PutUint32(rec[4:8], recs[i].checksum)
		binary.BigEndian.PutUint32(rec[8:12], curOff)
		binary.BigEndian.PutUint32(rec[12:16], recs[i].origLen)
		out.Write(rec[:])
		padded := (recs[i].origLen + 3) &^ 3
		curOff += padded
	}
	var zeroPad [4]byte
	for i := range recs {
		out.Write(recs[i].data)
		if rem := int(recs[i].origLen % 4); rem != 0 {
			out.Write(zeroPad[:4-rem])
		}
	}
	return out.Bytes(), nil
}

func maybeDecodeFontBytes(data []byte) ([]byte, error) {
	if len(data) < 12 {
		return nil, fmt.Errorf("font data too short")
	}
	if string(data[0:4]) == "wOFF" {
		return decodeWOFF1(data)
	}
	if string(data[0:4]) == "wOF2" {
		return nil, fmt.Errorf("WOFF2 requires Brotli (use TTF or WOFF1)")
	}
	sfnt := binary.BigEndian.Uint32(data[0:4])
	if sfnt != 0x00010000 && string(data[0:4]) != "true" {
		return nil, fmt.Errorf("unsupported font format (need TTF or WOFF1)")
	}
	return data, nil
}

func parseTTF(rawInput []byte, fallbackName string) (*parsedTTF, error) {
	data, err := maybeDecodeFontBytes(rawInput)
	if err != nil {
		return nil, err
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	if len(data) < 12+numTables*16 {
		return nil, fmt.Errorf("truncated TTF table directory")
	}
	type tblEntry struct {
		off uint32
		len uint32
	}
	tables := map[string]tblEntry{}
	for i := 0; i < numTables; i++ {
		base := 12 + i*16
		tag := string(data[base : base+4])
		off := binary.BigEndian.Uint32(data[base+8 : base+12])
		ln := binary.BigEndian.Uint32(data[base+12 : base+16])
		if uint64(off)+uint64(ln) <= uint64(len(data)) {
			tables[tag] = tblEntry{off: off, len: ln}
		}
	}

	head, okH := tables["head"]
	hhea, okHh := tables["hhea"]
	maxp, okM := tables["maxp"]
	hmtx, okHm := tables["hmtx"]
	cmap, okC := tables["cmap"]
	if !okH || !okHh || !okM || !okHm || !okC || head.len < 44 || hhea.len < 36 || maxp.len < 6 {
		return nil, fmt.Errorf("TTF missing required tables")
	}

	unitsPerEm := int(binary.BigEndian.Uint16(data[head.off+18 : head.off+20]))
	if unitsPerEm <= 0 {
		unitsPerEm = 1000
	}
	scale := func(v int) int {
		return (v * 1000) / unitsPerEm
	}

	xMin := scale(int(int16(binary.BigEndian.Uint16(data[head.off+36 : head.off+38]))))
	yMin := scale(int(int16(binary.BigEndian.Uint16(data[head.off+38 : head.off+40]))))
	xMax := scale(int(int16(binary.BigEndian.Uint16(data[head.off+40 : head.off+42]))))
	yMax := scale(int(int16(binary.BigEndian.Uint16(data[head.off+42 : head.off+44]))))

	ascent := scale(int(int16(binary.BigEndian.Uint16(data[hhea.off+4 : hhea.off+6]))))
	descent := scale(int(int16(binary.BigEndian.Uint16(data[hhea.off+6 : hhea.off+8]))))
	numHMetrics := int(binary.BigEndian.Uint16(data[hhea.off+34 : hhea.off+36]))
	numGlyphs := int(binary.BigEndian.Uint16(data[maxp.off+4 : maxp.off+6]))
	if numHMetrics <= 0 || int(hmtx.len) < numHMetrics*4 {
		return nil, fmt.Errorf("invalid hmtx table")
	}

	glyphWidth := func(gid int) uint16 {
		if gid < 0 || gid >= numGlyphs {
			return 500
		}
		idx := gid
		if idx >= numHMetrics {
			idx = numHMetrics - 1
		}
		off := hmtx.off + uint32(idx*4)
		adv := int(binary.BigEndian.Uint16(data[off : off+2]))
		w := scale(adv)
		if w < 0 {
			w = 0
		}
		return uint16(w)
	}

	if cmap.len < 4 {
		return nil, fmt.Errorf("invalid cmap table")
	}
	numSub := int(binary.BigEndian.Uint16(data[cmap.off+2 : cmap.off+4]))
	bestFmt4Off := uint32(0)
	bestFmt4Rank := 99
	bestFmt12Off := uint32(0)
	bestFmt12Rank := 99
	for i := 0; i < numSub && uint32(4+i*8+8) <= cmap.len; i++ {
		rec := cmap.off + uint32(4+i*8)
		plat := binary.BigEndian.Uint16(data[rec : rec+2])
		enc := binary.BigEndian.Uint16(data[rec+2 : rec+4])
		subOff := cmap.off + binary.BigEndian.Uint32(data[rec+4:rec+8])
		if subOff+4 > cmap.off+cmap.len {
			continue
		}
		fmtID := binary.BigEndian.Uint16(data[subOff : subOff+2])
		rank := 50
		if plat == 3 && (enc == 1 || enc == 10) {
			rank = 1
		} else if plat == 0 {
			rank = 2
		}
		if fmtID == 4 && subOff+14 <= cmap.off+cmap.len && rank < bestFmt4Rank {
			bestFmt4Rank = rank
			bestFmt4Off = subOff
		} else if fmtID == 12 && subOff+16 <= cmap.off+cmap.len && rank < bestFmt12Rank {
			bestFmt12Rank = rank
			bestFmt12Off = subOff
		}
	}
	if bestFmt4Off == 0 && bestFmt12Off == 0 {
		return nil, fmt.Errorf("TTF has no supported Unicode cmap (4 or 12)")
	}

	var lookupGID func(r rune) int
	if bestFmt4Off != 0 {
		segCountX2 := int(binary.BigEndian.Uint16(data[bestFmt4Off+6 : bestFmt4Off+8]))
		segCount := segCountX2 / 2
		endBase := bestFmt4Off + 14
		startBase := endBase + uint32(segCountX2) + 2
		deltaBase := startBase + uint32(segCountX2)
		rangeBase := deltaBase + uint32(segCountX2)
		if rangeBase+uint32(segCountX2) <= uint32(len(data)) {
			lookupGID = func(r rune) int {
				if r < 0 || r > 0xffff {
					return 0
				}
				code := uint16(r)
				for s := 0; s < segCount; s++ {
					so := uint32(s * 2)
					endC := binary.BigEndian.Uint16(data[endBase+so : endBase+so+2])
					if code > endC {
						continue
					}
					startC := binary.BigEndian.Uint16(data[startBase+so : startBase+so+2])
					if code < startC {
						return 0
					}
					idDelta := int16(binary.BigEndian.Uint16(data[deltaBase+so : deltaBase+so+2]))
					idRangeOff := binary.BigEndian.Uint16(data[rangeBase+so : rangeBase+so+2])
					if idRangeOff == 0 {
						return int(uint16(int(code) + int(idDelta)))
					}
					gidPos := rangeBase + so + uint32(idRangeOff) + uint32(code-startC)*2
					if gidPos+2 > uint32(len(data)) {
						return 0
					}
					gid := binary.BigEndian.Uint16(data[gidPos : gidPos+2])
					if gid == 0 {
						return 0
					}
					return int(uint16(int(gid) + int(idDelta)))
				}
				return 0
			}
		}
	}
	if lookupGID == nil && bestFmt12Off != 0 {
		nGroups := int(binary.BigEndian.Uint32(data[bestFmt12Off+12 : bestFmt12Off+16]))
		grpBase := bestFmt12Off + 16
		lookupGID = func(r rune) int {
			if r < 0 {
				return 0
			}
			code := uint32(r)
			for g := 0; g < nGroups && grpBase+uint32(g*12+12) <= uint32(len(data)); g++ {
				goff := grpBase + uint32(g*12)
				sCode := binary.BigEndian.Uint32(data[goff : goff+4])
				eCode := binary.BigEndian.Uint32(data[goff+4 : goff+8])
				sGID := binary.BigEndian.Uint32(data[goff+8 : goff+12])
				if code >= sCode && code <= eCode {
					return int(sGID + (code - sCode))
				}
			}
			return 0
		}
	}
	if lookupGID == nil {
		return nil, fmt.Errorf("failed to initialize TTF cmap")
	}

	var widths [224]uint16
	for b := 32; b <= 255; b++ {
		r := winAnsiByteToRune(byte(b))
		gid := lookupGID(r)
		widths[b-32] = glyphWidth(gid)
	}

	cleanName := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, fallbackName)
	if cleanName == "" {
		cleanName = "CustomFont"
	}

	capH := int(float64(ascent) * 0.72)
	if capH <= 0 {
		capH = 700
	}

	return &parsedTTF{
		psName:  cleanName,
		raw:     data,
		widths:  widths,
		ascent:  ascent,
		descent: descent,
		capH:    capH,
		bbox:    [4]int{xMin, yMin, xMax, yMax},
	}, nil
}

func isBuiltinPDFCustomFamily(fam string) bool {
	s := strings.ToLower(strings.Trim(strings.TrimSpace(fam), `"'`))
	switch s {
	case "", "sans", "sans-serif", "helvetica", "arial", "system-ui", "-apple-system",
		"serif", "times", "times new roman", "georgia",
		"mono", "monospace", "courier", "courier new":
		return true
	}
	return false
}

func parseCustomFontFamilyName(raw string) string {
	for _, part := range strings.Split(raw, ",") {
		clean := strings.Trim(strings.TrimSpace(part), `"'`)
		if clean == "" {
			continue
		}
		low := strings.ToLower(clean)
		if low == "sans-serif" || low == "serif" || low == "monospace" || low == "system-ui" || low == "-apple-system" {
			continue
		}
		return clean
	}
	return ""
}

func fontsCacheDir() string {
	d := filepath.Join(config.SysDir(), "fonts")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func safeFontSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == ' ' || r == '-' || r == '_' {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func splitCamelFontName(s string) string {
	if strings.Contains(s, " ") {
		return s
	}
	var b strings.Builder
	runes := []rune(strings.TrimSpace(s))
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) && unicode.IsLower(runes[i-1]) {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func variantSuffix(bold, italic bool) string {
	switch {
	case bold && italic:
		return "bolditalic"
	case bold:
		return "bold"
	case italic:
		return "italic"
	default:
		return "regular"
	}
}

func findLocalFontFiles(dirs []string, family string, bold, italic bool) string {
	slug := safeFontSlug(family)
	if slug == "" {
		return ""
	}
	slugNoSep := strings.ReplaceAll(slug, "_", "")
	wantVar := variantSuffix(bold, italic)

	type cand struct {
		path  string
		score int
	}
	var best cand

	considerFile := func(fullPath, name string) {
		nameLow := strings.ToLower(name)
		isTTF := strings.HasSuffix(nameLow, ".ttf")
		isWOFF := strings.HasSuffix(nameLow, ".woff")
		if !isTTF && !isWOFF {
			return
		}
		normName := strings.ReplaceAll(strings.ReplaceAll(nameLow, "-", ""), "_", "")
		if !strings.Contains(normName, slugNoSep) {
			return
		}
		sc := scoreTTFVariant(normName, wantVar)
		if isTTF {
			sc += 5
		}
		if sc > best.score {
			best = cand{path: fullPath, score: sc}
		}
	}

	scanDir := func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			if ent.IsDir() {
				lowD := strings.ToLower(ent.Name())
				if strings.Contains(lowD, slugNoSep) || filepath.Base(dir) == "fonts" {
					subEntries, sErr := os.ReadDir(filepath.Join(dir, ent.Name()))
					if sErr == nil {
						for _, se := range subEntries {
							if !se.IsDir() {
								considerFile(filepath.Join(dir, ent.Name(), se.Name()), se.Name())
							}
						}
					}
				}
				continue
			}
			considerFile(filepath.Join(dir, ent.Name()), ent.Name())
		}
	}

	for _, d := range dirs {
		if d != "" {
			scanDir(d)
		}
	}
	return best.path
}

func scoreTTFVariant(normName, wantVar string) int {
	hasBold := strings.Contains(normName, "bold") || strings.Contains(normName, "700")
	hasItalic := strings.Contains(normName, "italic") || strings.Contains(normName, "oblique")
	switch wantVar {
	case "bolditalic":
		if hasBold && hasItalic {
			return 100
		}
		if hasBold || hasItalic {
			return 50
		}
		return 20
	case "bold":
		if hasBold && !hasItalic {
			return 100
		}
		if hasBold {
			return 70
		}
		if !hasItalic {
			return 30
		}
		return 10
	case "italic":
		if hasItalic && !hasBold {
			return 100
		}
		if hasItalic {
			return 70
		}
		if !hasBold {
			return 30
		}
		return 10
	default:
		if !hasBold && !hasItalic {
			return 100
		}
		return 20
	}
}

const maxPDFFontBytes = 6 << 20

var (
	cssFontFaceURLRe  = regexp.MustCompile(`url\(([^)]+)\)`)
	cssBlockFaceRe    = regexp.MustCompile(`(?is)(?:/\*\s*([^*]+?)\s*\*/\s*)?@font-face\s*\{([^}]*)\}`)
	cssUnicodeRangeRe = regexp.MustCompile(`(?i)unicode-range\s*:\s*([^;]+)`)
	cssFontFamilyRe   = regexp.MustCompile(`(?i)font-family\s*:\s*([^;]+)`)
)

func parseFontFacesFromCSS(cssBody string) []fontFaceSpec {
	var faces []fontFaceSpec
	for _, m := range cssBlockFaceRe.FindAllStringSubmatch(cssBody, -1) {
		commentTag := strings.ToLower(strings.TrimSpace(m[1]))
		blk := m[2]
		blkLow := strings.ToLower(blk)

		var fam string
		if fm := cssFontFamilyRe.FindStringSubmatch(blk); len(fm) >= 2 {
			fam = strings.Trim(strings.TrimSpace(fm[1]), `"'`)
		}

		// Pick best url(...) inside src (prefer .ttf, then .woff, avoid .woff2 if alternatives exist)
		var bestURL string
		bestUScore := -999
		for _, um := range cssFontFaceURLRe.FindAllStringSubmatch(blk, -1) {
			u := strings.Trim(strings.TrimSpace(um[1]), `"'`)
			uLow := strings.ToLower(u)
			sc := 0
			switch {
			case strings.HasSuffix(uLow, ".ttf"):
				sc = 100
			case strings.HasSuffix(uLow, ".woff"):
				sc = 80
			case strings.HasSuffix(uLow, ".woff2"):
				sc = -100
			}
			if sc > bestUScore {
				bestUScore = sc
				bestURL = u
			}
		}
		if bestURL == "" {
			continue
		}

		isIt := strings.Contains(blkLow, "font-style: italic") || strings.Contains(blkLow, "font-style:italic")
		isBd := strings.Contains(blkLow, "font-weight: 700") || strings.Contains(blkLow, "font-weight:700") || strings.Contains(blkLow, "font-weight: bold")
		// Detect latin vs non-latin subset (Google Fonts puts /* latin */ or U+0000-00FF)
		isLat := commentTag == "latin" || strings.Contains(blkLow, "u+0000-00ff") || !strings.Contains(blkLow, "unicode-range")
		var unicodeRange string
		if match := cssUnicodeRangeRe.FindStringSubmatch(blk); len(match) > 0 {
			unicodeRange = match[1]
		}
		faces = append(faces, fontFaceSpec{
			family:       fam,
			src:          bestURL,
			bold:         isBd,
			italic:       isIt,
			isLatin:      isLat,
			unicodeRange: unicodeRange,
		})
	}
	return faces
}

func downloadFontToCache(ctx context.Context, rawURL, cacheName string) (string, error) {
	u := strings.Trim(strings.TrimSpace(rawURL), `"'`)
	if !strings.HasPrefix(strings.ToLower(u), "http://") && !strings.HasPrefix(strings.ToLower(u), "https://") {
		return "", fmt.Errorf("invalid font URL: %s", u)
	}
	if cacheName == "" {
		sum := sha256.Sum256([]byte(u))
		cacheName = hex.EncodeToString(sum[:8]) + "_v2.font"
	}
	target := filepath.Join(fontsCacheDir(), cacheName)
	if info, err := os.Stat(target); err == nil && info.Size() > 1000 {
		return target, nil
	}

	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Go-http-client/1.1")
	resp, err := (&http.Client{Transport: fontHTTPTransport, Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d fetching font", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPDFFontBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxPDFFontBytes {
		return "", fmt.Errorf("font exceeds %d MiB", maxPDFFontBytes>>20)
	}
	decoded, err := maybeDecodeFontBytes(data)
	if err != nil {
		return "", err
	}
	if err := config.AtomicWriteFile(target, decoded, 0o644); err != nil {
		return "", err
	}
	return target, nil
}

func fetchCSSStylesheetFaces(ctx context.Context, cssURL string) []fontFaceSpec {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cssURL, nil)
	if err != nil {
		return nil
	}
	// Go-http-client UA gets raw .ttf URLs from Google Fonts instead of WOFF2
	req.Header.Set("User-Agent", "Go-http-client/1.1")
	resp, err := (&http.Client{Transport: fontHTTPTransport, Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if !strings.Contains(string(raw), "@font-face") {
		return nil
	}
	return parseFontFacesFromCSS(string(raw))
}

func fetchGoogleFontVariant(ctx context.Context, family string, bold, italic bool, gfCache map[string][]fontFaceSpec) string {
	if ctx == nil {
		ctx = context.Background()
	}
	slug := safeFontSlug(family)
	if slug == "" {
		return ""
	}
	cacheFile := fmt.Sprintf("%s_%s_v2.ttf", slug, variantSuffix(bold, italic))
	cachedPath := filepath.Join(fontsCacheDir(), cacheFile)
	if info, err := os.Stat(cachedPath); err == nil && info.Size() > 1000 {
		return cachedPath
	}

	famKey := strings.ToLower(strings.TrimSpace(family))
	faces, seen := gfCache[famKey]
	if !seen {
		candidates := []string{strings.TrimSpace(family)}
		if split := splitCamelFontName(family); split != strings.TrimSpace(family) {
			candidates = append(candidates, split)
		}
		for _, candName := range candidates {
			escFam := url.QueryEscape(candName)
			urls := []string{
				fmt.Sprintf("https://fonts.googleapis.com/css2?family=%s:ital,wght@0,400;0,700;1,400;1,700", escFam),
				fmt.Sprintf("https://fonts.googleapis.com/css2?family=%s:wght@400;700", escFam),
				fmt.Sprintf("https://fonts.googleapis.com/css2?family=%s:wght@400", escFam),
				fmt.Sprintf("https://fonts.googleapis.com/css2?family=%s", escFam),
			}
			for _, cssURL := range urls {
				if parsed := fetchCSSStylesheetFaces(ctx, cssURL); len(parsed) > 0 {
					faces = parsed
					break
				}
			}
			if len(faces) > 0 {
				break
			}
		}
		gfCache[famKey] = faces
	}
	if len(faces) == 0 {
		return ""
	}

	bestURL := ""
	bestScore := -1
	for _, f := range faces {
		sc := 0
		if f.isLatin {
			sc += 1000
		}
		if f.bold == bold {
			sc += 20
		}
		if f.italic == italic {
			sc += 20
		}
		if strings.HasSuffix(strings.ToLower(f.src), ".ttf") {
			sc += 5
		}
		if sc > bestScore {
			bestScore = sc
			bestURL = f.src
		}
	}
	if bestURL == "" {
		return ""
	}
	p, err := downloadFontToCache(ctx, bestURL, cacheFile)
	if err != nil {
		return ""
	}
	return p
}

type fontResolver struct {
	ctx          context.Context
	workspaceDir string
	faces        []fontFaceSpec
	lowMem       bool
	gfCache      map[string][]fontFaceSpec
	cache        map[string]*parsedTTF
	failed       map[string]bool
	embedRefs    map[*parsedTTF]string
	embedList    []*parsedTTF
	unicode      *pdfFontCatalog
}

func newFontResolver(ctx context.Context, workspaceDir string, faces []fontFaceSpec, importURLs []string, lowMem bool) *fontResolver {
	allFaces := append([]fontFaceSpec(nil), faces...)
	for _, iu := range importURLs {
		u := strings.TrimSpace(iu)
		if strings.HasPrefix(strings.ToLower(u), "http://") || strings.HasPrefix(strings.ToLower(u), "https://") {
			allFaces = append(allFaces, fetchCSSStylesheetFaces(ctx, u)...)
		} else if sp, _, err := GetSafePath(workspaceDir, u); err == nil {
			if raw, rErr := os.ReadFile(sp); rErr == nil {
				allFaces = append(allFaces, parseFontFacesFromCSS(string(raw))...)
			}
		}
	}
	return &fontResolver{
		ctx:          ctx,
		workspaceDir: workspaceDir,
		faces:        allFaces,
		lowMem:       lowMem,
		gfCache:      map[string][]fontFaceSpec{},
		cache:        map[string]*parsedTTF{},
		failed:       map[string]bool{},
		embedRefs:    map[*parsedTTF]string{},
	}
}

func (fr *fontResolver) resolve(customFamily string, bold, italic bool) *parsedTTF {
	fam := strings.Trim(strings.TrimSpace(customFamily), `"'`)
	if isBuiltinPDFCustomFamily(fam) {
		return nil
	}
	key := strings.ToLower(fam) + ":" + variantSuffix(bold, italic)
	if t, ok := fr.cache[key]; ok {
		return t
	}
	if fr.failed[key] {
		return nil
	}

	var ttfPath string
	var bestFace *fontFaceSpec
	bestScore := -1
	for i := range fr.faces {
		f := &fr.faces[i]
		if !strings.EqualFold(strings.Trim(f.family, `"'`), fam) {
			continue
		}
		sc := 0
		if f.isLatin {
			sc += 1000
		}
		if f.bold == bold {
			sc += 20
		}
		if f.italic == italic {
			sc += 20
		}
		if sc > bestScore {
			bestScore = sc
			bestFace = f
		}
	}
	if bestFace != nil && bestFace.src != "" {
		src := strings.Trim(strings.TrimSpace(bestFace.src), `"'`)
		if strings.HasPrefix(strings.ToLower(src), "http://") || strings.HasPrefix(strings.ToLower(src), "https://") {
			if p, err := downloadFontToCache(fr.ctx, src, safeFontSlug(fam)+"_"+variantSuffix(bold, italic)+"_v2.ttf"); err == nil {
				ttfPath = p
			}
		} else {
			if sp, _, err := GetSafePath(fr.workspaceDir, src); err == nil {
				if _, sErr := os.Stat(sp); sErr == nil {
					ttfPath = sp
				}
			}
		}
	}

	if ttfPath == "" {
		dirs := []string{
			filepath.Join(fr.workspaceDir, "fonts"),
			fr.workspaceDir,
			fontsCacheDir(),
			"/usr/share/fonts",
			"/usr/local/share/fonts",
			"/Library/Fonts",
			"/System/Library/Fonts/Supplemental",
		}
		if h := config.HomeDir(); h != "" {
			dirs = append(dirs, filepath.Join(h, ".local", "share", "fonts"), filepath.Join(h, "Library", "Fonts"))
		}
		ttfPath = findLocalFontFiles(dirs, fam, bold, italic)
	}

	if ttfPath == "" {
		ttfPath = fetchGoogleFontVariant(fr.ctx, fam, bold, italic, fr.gfCache)
	}

	if ttfPath == "" {
		fr.failed[key] = true
		return nil
	}

	raw, err := os.ReadFile(ttfPath)
	if err != nil {
		fr.failed[key] = true
		return nil
	}
	parsed, err := parseTTF(raw, fam+"_"+variantSuffix(bold, italic))
	if err != nil {
		fr.failed[key] = true
		return nil
	}
	fr.cache[key] = parsed
	return parsed
}

func (fr *fontResolver) assignAlias(t *parsedTTF) string {
	if t == nil {
		return ""
	}
	if al, ok := fr.embedRefs[t]; ok {
		return al
	}
	al := fmt.Sprintf("CF%d", len(fr.embedList)+1)
	fr.embedRefs[t] = al
	fr.embedList = append(fr.embedList, t)
	return al
}

func (w *streamingPDFWriter) writeEmbeddedFonts() (map[string]int, error) {
	out := map[string]int{}
	if w.fonts == nil || len(w.fonts.embedList) == 0 {
		return out, nil
	}
	for _, tf := range w.fonts.embedList {
		alias := w.fonts.embedRefs[tf]
		var buf bytes.Buffer
		lvl := zlib.DefaultCompression
		if w.lowMem {
			lvl = zlib.BestSpeed
		}
		zw, err := zlib.NewWriterLevel(&buf, lvl)
		if err != nil {
			return nil, err
		}
		if _, err := zw.Write(tf.raw); err != nil {
			_ = zw.Close()
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		comp := buf.Bytes()

		streamID := w.nextObjID
		w.nextObjID++
		w.offsets[streamID] = w.offset
		hdr := fmt.Sprintf("%d 0 obj\n<< /Length %d /Length1 %d /Filter /FlateDecode >>\nstream\n",
			streamID, len(comp), len(tf.raw))
		if err := w.writeRaw(hdr); err != nil {
			return nil, err
		}
		if err := w.writeBytes(comp); err != nil {
			return nil, err
		}
		if err := w.writeRaw("\nendstream\nendobj\n"); err != nil {
			return nil, err
		}
		tf.raw = nil
		comp = nil

		descID := w.nextObjID
		w.nextObjID++
		descBody := fmt.Sprintf("<< /Type /FontDescriptor /FontName /%s /Flags 32 /FontBBox [%d %d %d %d] /ItalicAngle 0 /Ascent %d /Descent %d /CapHeight %d /StemV 80 /FontFile2 %d 0 R >>",
			tf.psName, tf.bbox[0], tf.bbox[1], tf.bbox[2], tf.bbox[3], tf.ascent, tf.descent, tf.capH, streamID)
		if err := w.writeObject(descID, []byte(descBody)); err != nil {
			return nil, err
		}

		var wb strings.Builder
		wb.WriteString("[ ")
		for _, wVal := range tf.widths {
			wb.WriteString(fmt.Sprintf("%d ", wVal))
		}
		wb.WriteByte(']')

		fontID := w.nextObjID
		w.nextObjID++
		fontBody := fmt.Sprintf("<< /Type /Font /Subtype /TrueType /BaseFont /%s /FirstChar 32 /LastChar 255 /Widths %s /FontDescriptor %d 0 R /Encoding /WinAnsiEncoding >>",
			tf.psName, wb.String(), descID)
		if err := w.writeObject(fontID, []byte(fontBody)); err != nil {
			return nil, err
		}
		out[alias] = fontID
		if w.lowMem {
			runtime.GC()
		}
	}
	return out, nil
}

var fontHTTPTransport http.RoundTripper = &http.Transport{
	DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return publichttp.Dial(ctx, &net.Dialer{Timeout: 10 * time.Second}, network, address)
	},
	ForceAttemptHTTP2: true, IdleConnTimeout: 30 * time.Second,
}
