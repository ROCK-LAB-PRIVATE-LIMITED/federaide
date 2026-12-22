package tools

import (
	"context"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	notoStylesheetBase = "https://cdn.jsdelivr.net/npm/@fontsource/"
	notoFetchLimit     = 30 * time.Second
)

type notoRuneRange struct {
	first, last rune
}

type notoSubset struct {
	url    string
	ranges []notoRuneRange
}

type notoFallback struct {
	ctx          context.Context
	cjk          string
	cjkLanguages []string
	deadline     time.Time
	families     map[string][]notoSubset
	attempted    map[string]bool
}

// Pick a regional family when the document provides a script hint. Han alone
// is ambiguous and defaults to Simplified Chinese unless CSS names a family.
func notoCJKHint(text string) string {
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			return "Noto Sans JP"
		case unicode.Is(unicode.Hangul, r):
			return "Noto Sans KR"
		case unicode.Is(unicode.Bopomofo, r):
			return "Noto Sans TC"
		}
	}
	return ""
}

// Language hints only need to disambiguate shared Han characters. Other
// scripts already identify the relevant fallback through their Unicode text.
func notoCJKLanguageFamilies(languages []string) []string {
	var families []string
	for _, language := range languages {
		lang := strings.ToLower(strings.TrimSpace(language))
		lang = strings.NewReplacer("_", "-", "(", "", ")", "").Replace(lang)
		parts := strings.Split(lang, "-")
		var family string
		switch {
		case lang == "traditional chinese", lang == "chinese traditional":
			family = "Noto Sans TC"
		case lang == "simplified chinese", lang == "chinese simplified", lang == "chinese":
			family = "Noto Sans SC"
		case parts[0] == "zh", parts[0] == "cmn", parts[0] == "yue":
			if slices.Contains(parts, "hant") || slices.Contains(parts, "tw") ||
				slices.Contains(parts, "hk") || slices.Contains(parts, "mo") {
				family = "Noto Sans TC"
			} else {
				family = "Noto Sans SC"
			}
		case lang == "japanese", parts[0] == "ja":
			family = "Noto Sans JP"
		case lang == "korean", parts[0] == "ko":
			family = "Noto Sans KR"
		}
		if family != "" && !slices.Contains(families, family) {
			families = append(families, family)
		}
	}
	return families
}

func notoFamily(r rune, cjk string) string {
	switch {
	case unicode.In(r, unicode.Hiragana, unicode.Katakana):
		return "Noto Sans JP"
	case unicode.Is(unicode.Hangul, r):
		return "Noto Sans KR"
	case unicode.Is(unicode.Bopomofo, r):
		return "Noto Sans TC"
	case unicode.Is(unicode.Han, r) || r >= 0x3000 && r <= 0x303f:
		if cjk != "" {
			return cjk
		}
		return "Noto Sans SC"
	case unicode.In(r, unicode.Latin, unicode.Cyrillic, unicode.Greek):
		return "Noto Sans"
	case unicode.In(r, unicode.Common, unicode.Inherited):
		return "Noto Sans Symbols 2"
	}
	for name, script := range unicode.Scripts {
		if unicode.Is(script, r) {
			if name == "Tibetan" {
				return "Noto Serif Tibetan"
			}
			return "Noto Sans " + strings.ReplaceAll(name, "_", " ")
		}
	}
	return ""
}

func (f *notoFallback) fetch(c *pdfFontCatalog, r rune, cluster, preferred string) *pdfUnicodeFace {
	if f.ctx == nil {
		return nil
	}
	if f.deadline.IsZero() {
		f.deadline = time.Now().Add(notoFetchLimit)
		f.families = make(map[string][]notoSubset)
		f.attempted = make(map[string]bool)
	}
	if f.ctx.Err() != nil || !time.Now().Before(f.deadline) || len(f.attempted) >= 96 || c.localSize >= c.fontBudget() {
		return nil
	}
	ctx, cancel := context.WithDeadline(f.ctx, f.deadline)
	defer cancel()
	han := unicode.Is(unicode.Han, r) || r >= 0x3000 && r <= 0x303f
	var candidates []string
	if han {
		candidates = append(candidates, f.cjkLanguages...)
	}
	preferred = strings.TrimSpace(preferred)
	if strings.HasPrefix(strings.ToLower(preferred), "noto ") {
		candidates = append(candidates, preferred)
	}
	candidates = append(candidates, notoFamily(r, f.cjk))
	if han {
		// A document can mix regional forms. A family selected from nearby
		// kana or Hangul does not necessarily cover every Han code point.
		candidates = append(candidates, "Noto Sans SC", "Noto Sans TC", "Noto Sans JP", "Noto Sans KR")
	}
	seenSlugs := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		slug := strings.ReplaceAll(safeFontSlug(candidate), "_", "-")
		if slug == "" || seenSlugs[slug] {
			continue
		}
		seenSlugs[slug] = true
		subsets, seen := f.families[slug]
		if !seen {
			if len(f.families) >= 12 {
				continue
			}
			subsets = loadNotoSubsets(ctx, slug)
			f.families[slug] = subsets
		}
		for _, subset := range subsets {
			if ctx.Err() != nil || len(f.attempted) >= 96 {
				return nil
			}
			if f.attempted[subset.url] || !subset.covers(cluster) {
				continue
			}
			f.attempted[subset.url] = true
			file, err := downloadFontToCache(ctx, subset.url, "")
			if err != nil {
				continue
			}
			// Keep the path available if the subset supports some, but not all,
			// of the requested grapheme.
			c.paths = append(c.paths, file)
			if face := c.loadFont(file, r, cluster); face != nil {
				return c.rememberFont(face)
			}
		}
	}
	return nil
}

func loadNotoSubsets(ctx context.Context, slug string) []notoSubset {
	// Request a regular face because fallback is selected by glyph coverage.
	// The public package publishes WOFF1 alongside WOFF2 for each Unicode range.
	base := notoStylesheetBase + slug + "/"
	faces := fetchCSSStylesheetFaces(ctx, base+"400.css")
	var subsets []notoSubset
	for _, face := range faces {
		file, ok := strings.CutPrefix(face.src, "./files/")
		if !ok || path.Base(file) != file || !strings.HasSuffix(file, ".woff") {
			continue
		}
		ranges := parseNotoRanges(face.unicodeRange)
		if len(ranges) == 0 {
			continue
		}
		subsets = append(subsets, notoSubset{url: base + "files/" + file, ranges: ranges})
	}
	return subsets
}

func parseNotoRanges(value string) []notoRuneRange {
	var ranges []notoRuneRange
	for item := range strings.SplitSeq(value, ",") {
		item, ok := strings.CutPrefix(strings.ToUpper(strings.TrimSpace(item)), "U+")
		if !ok {
			continue
		}
		lo, hi, pair := strings.Cut(item, "-")
		if !pair {
			hi = lo
		}
		first, e1 := strconv.ParseInt(strings.ReplaceAll(lo, "?", "0"), 16, 32)
		last, e2 := strconv.ParseInt(strings.ReplaceAll(hi, "?", "F"), 16, 32)
		if e1 == nil && e2 == nil && first <= last && last <= unicode.MaxRune {
			ranges = append(ranges, notoRuneRange{rune(first), rune(last)})
		}
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].first < ranges[j].first })
	merged := ranges[:0]
	for _, span := range ranges {
		if n := len(merged); n > 0 && span.first <= merged[n-1].last+1 {
			merged[n-1].last = max(merged[n-1].last, span.last)
		} else {
			merged = append(merged, span)
		}
	}
	return merged
}

func (s notoSubset) covers(text string) bool {
	for _, r := range text {
		if isPDFTextControl(r) {
			continue
		}
		i := sort.Search(len(s.ranges), func(i int) bool { return s.ranges[i].last >= r })
		if i >= len(s.ranges) || s.ranges[i].first > r {
			return false
		}
	}
	return true
}
