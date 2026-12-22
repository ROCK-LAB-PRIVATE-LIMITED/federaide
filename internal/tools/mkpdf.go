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
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"github.com/rock-lab/fedlite/internal/debuglog"
)

type makePDFJob struct {
	WorkspaceDir string   `json:"workspace_dir"`
	Markdown     string   `json:"markdown"`
	MarkdownPath string   `json:"markdown_path"`
	OutputPath   string   `json:"output_path"`
	CSSPath      string   `json:"css_path"`
	Languages    []string `json:"languages,omitempty"`
	LowMem       bool     `json:"low_mem"`
}

func RunMakePDFWorker(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: --make-pdf <job.json>")
		return 2
	}
	raw, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "read job: %v\n", err)
		return 1
	}
	var job makePDFJob
	if err := json.Unmarshal(raw, &job); err != nil {
		fmt.Fprintf(os.Stderr, "parse job: %v\n", err)
		return 1
	}
	res, err := renderMarkdownToPDFCore(context.Background(), job.WorkspaceDir, job.Markdown, job.MarkdownPath, job.OutputPath, job.CSSPath, job.Languages, job.LowMem, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	fmt.Print(res)
	return 0
}

func RenderMarkdownToPDF(ctx context.Context, workspaceDir, markdown, markdownPath, outputPath, cssPath string, languages []string, logFn func(string)) string {
	lowMem := lowMemoryPDF.Load()
	if !lowMem {
		res, err := renderMarkdownToPDFCore(ctx, workspaceDir, markdown, markdownPath, outputPath, cssPath, languages, false, logFn)
		if err != nil {
			return fmt.Sprintf("Error rendering PDF: %v", err)
		}
		return res
	}

	tmpDir, err := os.MkdirTemp("", "fedlite-mkpdf-")
	if err != nil {
		return fmt.Sprintf("Error rendering PDF: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	jobPath := filepath.Join(tmpDir, "job.json")
	jobBytes, err := json.Marshal(makePDFJob{
		WorkspaceDir: workspaceDir,
		Markdown:     markdown,
		MarkdownPath: markdownPath,
		OutputPath:   outputPath,
		CSSPath:      cssPath,
		Languages:    languages,
		LowMem:       true,
	})
	if err != nil {
		return fmt.Sprintf("Error rendering PDF: %v", err)
	}
	if err := os.WriteFile(jobPath, jobBytes, 0o600); err != nil {
		return fmt.Sprintf("Error rendering PDF: %v", err)
	}

	if logFn != nil {
		logFn("Rendering Markdown to PDF (worker)...")
	}
	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	}
	cmd := exec.CommandContext(ctx, exePath, "--make-pdf", jobPath)
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	if err := cmd.Run(); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return "Error rendering PDF: aborted by user."
		}
		errTxt := strings.TrimSpace(stderrBuf.String())
		if errTxt == "" {
			errTxt = err.Error()
		}
		return fmt.Sprintf("Error rendering PDF: %s", errTxt)
	}
	out := strings.TrimSpace(stdoutBuf.String())
	if out == "" {
		return "Successfully rendered PDF."
	}
	return out
}

// --- CSS Parsing & Defaults ---

type pdfColor struct {
	r, g, b float64
	set     bool
}

type pdfElemStyle struct {
	fontFamily   string // "sans", "serif", "mono"
	customFont   string // optional custom TTF family name (e.g. "Inter", "Space Grotesk")
	fontSize     float64
	lineHeight   float64 // multiplier if <= 4, else pt
	color        pdfColor
	bgColor      pdfColor
	borderColor  pdfColor
	hasBorderBot bool
	marginTop    float64
	marginBottom float64
	padding      float64
	align        string // "left", "center", "right"
	maxWidthPct  float64
	maxWidthPt   float64
	maxHeightPt  float64
}

type pdfStyleSheet struct {
	pageW       float64
	pageH       float64
	marginTop   float64
	marginRight float64
	marginBot   float64
	marginLeft  float64
	pageBg      pdfColor
	showFooter  bool
	fontFaces   []fontFaceSpec
	importURLs  []string

	body       pdfElemStyle
	headings   [7]pdfElemStyle
	link       pdfElemStyle
	codeInline pdfElemStyle
	codeBlock  pdfElemStyle
	blockquote pdfElemStyle
	table      pdfElemStyle
	th         pdfElemStyle
	td         pdfElemStyle
	tableEven  pdfElemStyle
	hr         pdfElemStyle
	img        pdfElemStyle
	li         pdfElemStyle
}

func hexColor(r, g, b uint8) pdfColor {
	return pdfColor{r: float64(r) / 255.0, g: float64(g) / 255.0, b: float64(b) / 255.0, set: true}
}

func defaultPDFStyleSheet() pdfStyleSheet {
	ss := pdfStyleSheet{
		pageW:       612,
		pageH:       792,
		marginTop:   50,
		marginRight: 50,
		marginBot:   50,
		marginLeft:  50,
		showFooter:  true,
		body: pdfElemStyle{
			fontFamily:   "sans",
			fontSize:     10.5,
			lineHeight:   1.45,
			color:        hexColor(30, 41, 59),
			marginBottom: 8,
			align:        "left",
		},
		link: pdfElemStyle{
			color: hexColor(37, 99, 235),
		},
		codeInline: pdfElemStyle{
			fontFamily: "mono",
			fontSize:   9.5,
			color:      hexColor(190, 24, 93),
			bgColor:    hexColor(241, 245, 249),
			padding:    2,
		},
		codeBlock: pdfElemStyle{
			fontFamily:   "mono",
			fontSize:     8.8,
			lineHeight:   1.38,
			color:        hexColor(15, 23, 42),
			bgColor:      hexColor(241, 245, 249),
			borderColor:  hexColor(203, 213, 225),
			marginTop:    4,
			marginBottom: 10,
			padding:      8,
		},
		blockquote: pdfElemStyle{
			fontFamily:   "sans",
			fontSize:     10.2,
			lineHeight:   1.42,
			color:        hexColor(71, 85, 105),
			bgColor:      hexColor(248, 250, 252),
			borderColor:  hexColor(59, 130, 246),
			marginTop:    4,
			marginBottom: 10,
			padding:      8,
		},
		table: pdfElemStyle{
			fontSize:     9.5,
			lineHeight:   1.35,
			color:        hexColor(30, 41, 59),
			borderColor:  hexColor(203, 213, 225),
			marginTop:    6,
			marginBottom: 10,
			padding:      5,
		},
		th: pdfElemStyle{
			fontSize: 9.5,
			color:    hexColor(15, 23, 42),
			bgColor:  hexColor(226, 232, 240),
			padding:  5,
		},
		td: pdfElemStyle{
			fontSize: 9.5,
			color:    hexColor(30, 41, 59),
			padding:  5,
		},
		tableEven: pdfElemStyle{
			bgColor: hexColor(248, 250, 252),
		},
		hr: pdfElemStyle{
			borderColor:  hexColor(203, 213, 225),
			marginTop:    8,
			marginBottom: 10,
		},
		img: pdfElemStyle{
			marginTop:    6,
			marginBottom: 10,
			align:        "center",
			maxWidthPct:  100,
			maxHeightPt:  520,
		},
		li: pdfElemStyle{
			marginBottom: 4,
		},
	}

	hSizes := []float64{0, 22, 17, 14, 12, 11, 10.5}
	hTop := []float64{0, 14, 14, 11, 9, 8, 6}
	hBot := []float64{0, 8, 6, 5, 4, 4, 4}
	for lvl := 1; lvl <= 6; lvl++ {
		ss.headings[lvl] = pdfElemStyle{
			fontFamily:   "sans",
			fontSize:     hSizes[lvl],
			lineHeight:   1.25,
			color:        hexColor(15, 23, 42),
			borderColor:  hexColor(203, 213, 225),
			hasBorderBot: lvl <= 2,
			marginTop:    hTop[lvl],
			marginBottom: hBot[lvl],
			align:        "left",
		}
	}
	return ss
}

var (
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssImportRe  = regexp.MustCompile(`(?is)@import\s+(?:url\(\s*['"]?([^'")]+)['"]?\s*\)|['"]([^'"]+)['"])\s*;`)
	namedColors  = map[string]pdfColor{
		"black":     hexColor(0, 0, 0),
		"white":     hexColor(255, 255, 255),
		"red":       hexColor(220, 38, 38),
		"green":     hexColor(22, 163, 74),
		"blue":      hexColor(37, 99, 235),
		"navy":      hexColor(30, 58, 138),
		"teal":      hexColor(13, 148, 136),
		"purple":    hexColor(147, 51, 234),
		"orange":    hexColor(234, 88, 12),
		"yellow":    hexColor(234, 179, 8),
		"gray":      hexColor(107, 114, 128),
		"grey":      hexColor(107, 114, 128),
		"darkgray":  hexColor(55, 65, 81),
		"darkgrey":  hexColor(55, 65, 81),
		"lightgray": hexColor(229, 231, 235),
		"lightgrey": hexColor(229, 231, 235),
		"slategray": hexColor(100, 116, 139),
		"slategrey": hexColor(100, 116, 139),
		"crimson":   hexColor(220, 20, 60),
		"indigo":    hexColor(79, 70, 229),
		"cyan":      hexColor(6, 182, 212),
		"magenta":   hexColor(217, 70, 239),
		"pink":      hexColor(236, 72, 153),
		"brown":     hexColor(120, 53, 15),
	}
)

func parseCSSColor(raw string) (pdfColor, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "none" || s == "transparent" {
		return pdfColor{}, false
	}
	if c, ok := namedColors[s]; ok {
		return c, true
	}
	if strings.HasPrefix(s, "#") {
		h := s[1:]
		if len(h) == 3 {
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		}
		if len(h) == 6 || len(h) == 8 {
			v, err := strconv.ParseUint(h[:6], 16, 32)
			if err == nil {
				return hexColor(uint8((v>>16)&0xff), uint8((v>>8)&0xff), uint8(v&0xff)), true
			}
		}
	}
	if strings.HasPrefix(s, "rgb(") && strings.HasSuffix(s, ")") {
		parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(s, "rgb("), ")"), ",")
		if len(parts) == 3 {
			r, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			g, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			b, e3 := strconv.Atoi(strings.TrimSpace(parts[2]))
			if e1 == nil && e2 == nil && e3 == nil {
				return hexColor(clampU8(r), clampU8(g), clampU8(b)), true
			}
		}
	}
	return pdfColor{}, false
}

func clampU8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func parseCSSLengthPt(raw string) (float64, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || strings.HasSuffix(s, "%") {
		return 0, false
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "pt"):
		s = strings.TrimSuffix(s, "pt")
	case strings.HasSuffix(s, "px"):
		s = strings.TrimSuffix(s, "px")
		mult = 0.75
	case strings.HasSuffix(s, "in"):
		s = strings.TrimSuffix(s, "in")
		mult = 72.0
	case strings.HasSuffix(s, "cm"):
		s = strings.TrimSuffix(s, "cm")
		mult = 28.3465
	case strings.HasSuffix(s, "mm"):
		s = strings.TrimSuffix(s, "mm")
		mult = 2.83465
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, false
	}
	return v * mult, true
}

func parseCSSFontFamily(raw string) string {
	s := strings.ToLower(raw)
	switch {
	case strings.Contains(s, "mono") || strings.Contains(s, "courier") || strings.Contains(s, "consolas") || strings.Contains(s, "menlo"):
		return "mono"
	case strings.Contains(s, "serif") && !strings.Contains(s, "sans"):
		return "serif"
	case strings.Contains(s, "times") || strings.Contains(s, "georgia") || strings.Contains(s, "garamond"):
		return "serif"
	case strings.Contains(s, "sans") || strings.Contains(s, "helvetica") || strings.Contains(s, "arial") || strings.Contains(s, "inter") || strings.Contains(s, "system"):
		return "sans"
	}
	return ""
}

func applyDeclToElem(st *pdfElemStyle, prop, val string) {
	switch prop {
	case "font-family":
		if f := parseCSSFontFamily(val); f != "" {
			st.fontFamily = f
		}
		if cf := parseCustomFontFamilyName(val); cf != "" {
			st.customFont = cf
		} else {
			st.customFont = ""
		}
	case "font-size":
		if pt, ok := parseCSSLengthPt(val); ok && pt > 1 {
			st.fontSize = pt
		}
	case "line-height":
		v := strings.TrimSpace(strings.ToLower(val))
		if strings.HasSuffix(v, "%") {
			if p, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64); err == nil && p > 0 {
				st.lineHeight = p / 100.0
			}
		} else if strings.HasSuffix(v, "pt") || strings.HasSuffix(v, "px") {
			if pt, ok := parseCSSLengthPt(v); ok && pt > 1 {
				st.lineHeight = pt
			}
		} else if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0.5 {
			st.lineHeight = f
		}
	case "color":
		if c, ok := parseCSSColor(val); ok {
			st.color = c
		}
	case "background-color", "background":
		for _, tok := range strings.Fields(val) {
			if c, ok := parseCSSColor(tok); ok {
				st.bgColor = c
				break
			}
		}
	case "border-color", "border-left-color", "border-bottom-color":
		if c, ok := parseCSSColor(val); ok {
			st.borderColor = c
		}
	case "border", "border-left", "border-bottom":
		for _, tok := range strings.Fields(val) {
			if c, ok := parseCSSColor(tok); ok {
				st.borderColor = c
			}
		}
		if prop == "border-bottom" {
			st.hasBorderBot = !strings.EqualFold(strings.TrimSpace(val), "none") && strings.TrimSpace(val) != "0"
		}
	case "margin":
		flds := strings.Fields(val)
		if len(flds) == 1 {
			if pt, ok := parseCSSLengthPt(flds[0]); ok {
				st.marginTop, st.marginBottom = pt, pt
			}
		} else if len(flds) >= 3 {
			if pt, ok := parseCSSLengthPt(flds[0]); ok {
				st.marginTop = pt
			}
			if pt, ok := parseCSSLengthPt(flds[2]); ok {
				st.marginBottom = pt
			}
		} else if len(flds) == 2 {
			if pt, ok := parseCSSLengthPt(flds[0]); ok {
				st.marginTop, st.marginBottom = pt, pt
			}
		}
		for _, tok := range flds {
			if strings.EqualFold(tok, "auto") {
				st.align = "center"
			}
		}
	case "margin-top":
		if pt, ok := parseCSSLengthPt(val); ok {
			st.marginTop = pt
		}
	case "margin-bottom":
		if pt, ok := parseCSSLengthPt(val); ok {
			st.marginBottom = pt
		}
	case "padding":
		flds := strings.Fields(val)
		if len(flds) >= 1 {
			if pt, ok := parseCSSLengthPt(flds[0]); ok {
				st.padding = pt
			}
		}
	case "text-align", "align":
		al := strings.ToLower(strings.TrimSpace(val))
		if al == "left" || al == "center" || al == "right" {
			st.align = al
		}
	case "max-width", "width":
		v := strings.TrimSpace(val)
		if strings.HasSuffix(v, "%") {
			if p, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64); err == nil && p > 0 && p <= 100 {
				st.maxWidthPct = p
			}
		} else if pt, ok := parseCSSLengthPt(v); ok && pt > 10 {
			st.maxWidthPt = pt
		}
	case "max-height":
		if pt, ok := parseCSSLengthPt(val); ok && pt > 10 {
			st.maxHeightPt = pt
		}
	}
}

func parsePDFStyleCSS(rawCSS string) pdfStyleSheet {
	ss := defaultPDFStyleSheet()
	clean := cssCommentRe.ReplaceAllString(rawCSS, "")
	for _, im := range cssImportRe.FindAllStringSubmatch(clean, -1) {
		u := strings.TrimSpace(im[1])
		if u == "" {
			u = strings.TrimSpace(im[2])
		}
		if u != "" {
			ss.importURLs = append(ss.importURLs, u)
		}
	}
	clean = cssImportRe.ReplaceAllString(clean, "")

	for _, block := range strings.Split(clean, "}") {
		parts := strings.SplitN(block, "{", 2)
		if len(parts) != 2 {
			continue
		}
		selRaw := strings.TrimSpace(parts[0])
		declRaw := strings.TrimSpace(parts[1])
		if selRaw == "" || declRaw == "" {
			continue
		}
		var decls [][2]string
		for _, item := range strings.Split(declRaw, ";") {
			kv := strings.SplitN(item, ":", 2)
			if len(kv) != 2 {
				continue
			}
			p := strings.ToLower(strings.TrimSpace(kv[0]))
			v := strings.TrimSpace(strings.TrimSuffix(kv[1], "!important"))
			if p != "" && v != "" {
				decls = append(decls, [2]string{p, v})
			}
		}
		if len(decls) == 0 {
			continue
		}

		for _, sel := range strings.Split(selRaw, ",") {
			s := strings.ToLower(strings.TrimSpace(sel))
			switch s {
			case "@font-face":
				var ff fontFaceSpec
				ff.isLatin = true
				for _, kv := range decls {
					switch kv[0] {
					case "font-family":
						ff.family = strings.Trim(strings.TrimSpace(kv[1]), `"'`)
					case "font-weight":
						wLow := strings.ToLower(kv[1])
						ff.bold = strings.Contains(wLow, "bold") || wLow == "700" || wLow == "800" || wLow == "600"
					case "font-style":
						ff.italic = strings.Contains(strings.ToLower(kv[1]), "italic")
					case "src":
						if um := cssFontFaceURLRe.FindStringSubmatch(kv[1]); len(um) >= 2 {
							ff.src = strings.Trim(strings.TrimSpace(um[1]), `"'`)
						}
					}
				}
				if ff.family != "" && ff.src != "" {
					ss.fontFaces = append(ss.fontFaces, ff)
				}
			case "@page":
				for _, kv := range decls {
					switch kv[0] {
					case "size":
						flds := strings.Fields(strings.ToLower(kv[1]))
						landscape := false
						var dims []float64
						for _, tok := range flds {
							switch tok {
							case "a4":
								ss.pageW, ss.pageH = 595.28, 841.89
							case "letter":
								ss.pageW, ss.pageH = 612, 792
							case "legal":
								ss.pageW, ss.pageH = 612, 1008
							case "landscape":
								landscape = true
							case "portrait":
								landscape = false
							default:
								if pt, ok := parseCSSLengthPt(tok); ok && pt >= 72 {
									dims = append(dims, pt)
								}
							}
						}
						if len(dims) >= 2 {
							ss.pageW, ss.pageH = dims[0], dims[1]
						}
						if landscape && ss.pageW < ss.pageH {
							ss.pageW, ss.pageH = ss.pageH, ss.pageW
						}
					case "margin":
						flds := strings.Fields(kv[1])
						var pts []float64
						for _, tok := range flds {
							if pt, ok := parseCSSLengthPt(tok); ok {
								pts = append(pts, pt)
							}
						}
						switch len(pts) {
						case 1:
							ss.marginTop, ss.marginRight, ss.marginBot, ss.marginLeft = pts[0], pts[0], pts[0], pts[0]
						case 2:
							ss.marginTop, ss.marginBot = pts[0], pts[0]
							ss.marginRight, ss.marginLeft = pts[1], pts[1]
						case 3:
							ss.marginTop, ss.marginRight, ss.marginLeft, ss.marginBot = pts[0], pts[1], pts[1], pts[2]
						case 4:
							ss.marginTop, ss.marginRight, ss.marginBot, ss.marginLeft = pts[0], pts[1], pts[2], pts[3]
						}
					case "margin-top":
						if pt, ok := parseCSSLengthPt(kv[1]); ok {
							ss.marginTop = pt
						}
					case "margin-right":
						if pt, ok := parseCSSLengthPt(kv[1]); ok {
							ss.marginRight = pt
						}
					case "margin-bottom":
						if pt, ok := parseCSSLengthPt(kv[1]); ok {
							ss.marginBot = pt
						}
					case "margin-left":
						if pt, ok := parseCSSLengthPt(kv[1]); ok {
							ss.marginLeft = pt
						}
					case "background", "background-color":
						for _, tok := range strings.Fields(kv[1]) {
							if c, ok := parseCSSColor(tok); ok {
								ss.pageBg = c
								break
							}
						}
					case "page-numbers", "footer":
						v := strings.ToLower(strings.TrimSpace(kv[1]))
						ss.showFooter = v != "none" && v != "false" && v != "off"
					}
				}
			case "body", ":root", "p":
				for _, kv := range decls {
					applyDeclToElem(&ss.body, kv[0], kv[1])
					if s != "p" && kv[0] == "font-family" {
						for lvl := 1; lvl <= 6; lvl++ {
							if f := parseCSSFontFamily(kv[1]); f != "" {
								ss.headings[lvl].fontFamily = f
							}
							if cf := parseCustomFontFamilyName(kv[1]); cf != "" {
								ss.headings[lvl].customFont = cf
							}
						}
					}
				}
				if s == "body" {
					for _, kv := range decls {
						if kv[0] == "background" || kv[0] == "background-color" {
							for _, tok := range strings.Fields(kv[1]) {
								if c, ok := parseCSSColor(tok); ok {
									ss.pageBg = c
									break
								}
							}
						}
					}
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				lvl := int(s[1] - '0')
				for _, kv := range decls {
					applyDeclToElem(&ss.headings[lvl], kv[0], kv[1])
				}
			case "a":
				for _, kv := range decls {
					applyDeclToElem(&ss.link, kv[0], kv[1])
				}
			case "code":
				for _, kv := range decls {
					applyDeclToElem(&ss.codeInline, kv[0], kv[1])
				}
			case "pre", "pre code":
				for _, kv := range decls {
					applyDeclToElem(&ss.codeBlock, kv[0], kv[1])
				}
			case "blockquote":
				for _, kv := range decls {
					applyDeclToElem(&ss.blockquote, kv[0], kv[1])
				}
			case "table":
				for _, kv := range decls {
					applyDeclToElem(&ss.table, kv[0], kv[1])
				}
			case "th":
				for _, kv := range decls {
					applyDeclToElem(&ss.th, kv[0], kv[1])
				}
			case "td":
				for _, kv := range decls {
					applyDeclToElem(&ss.td, kv[0], kv[1])
				}
			case "tr:nth-child(even)", "tbody tr:nth-child(even)":
				for _, kv := range decls {
					applyDeclToElem(&ss.tableEven, kv[0], kv[1])
				}
			case "hr":
				for _, kv := range decls {
					applyDeclToElem(&ss.hr, kv[0], kv[1])
				}
			case "img":
				for _, kv := range decls {
					applyDeclToElem(&ss.img, kv[0], kv[1])
				}
			case "li", "ul", "ol":
				for _, kv := range decls {
					applyDeclToElem(&ss.li, kv[0], kv[1])
				}
			}
		}
	}
	return ss
}

// --- Exact Adobe AFM Width Tables & WinAnsi Mapping ---

var helveticaWidths = [95]uint16{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

var helveticaBoldWidths = [95]uint16{
	278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611,
	975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 333, 278, 333, 584, 556,
	333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611,
	611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584,
}

var timesWidths = [95]uint16{
	250, 333, 408, 500, 500, 833, 778, 180, 333, 333, 500, 564, 250, 333, 250, 278,
	500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 278, 278, 564, 564, 564, 444,
	921, 722, 667, 667, 722, 611, 556, 722, 722, 333, 389, 722, 611, 889, 722, 722,
	556, 722, 667, 556, 611, 722, 722, 944, 722, 722, 611, 333, 278, 333, 469, 500,
	333, 444, 500, 444, 500, 444, 333, 500, 500, 278, 278, 500, 278, 778, 500, 500,
	500, 500, 333, 389, 278, 500, 500, 722, 500, 500, 444, 480, 200, 480, 541,
}

var timesBoldWidths = [95]uint16{
	250, 333, 555, 500, 500, 1000, 833, 278, 333, 333, 500, 570, 250, 333, 250, 278,
	500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 333, 333, 570, 570, 570, 500,
	930, 722, 667, 722, 722, 667, 611, 778, 778, 389, 500, 778, 667, 944, 722, 778,
	611, 778, 722, 556, 667, 722, 722, 1000, 722, 722, 667, 333, 278, 333, 581, 500,
	333, 500, 556, 444, 556, 444, 333, 500, 556, 278, 333, 556, 278, 833, 556, 500,
	556, 556, 444, 389, 333, 556, 500, 722, 500, 500, 444, 394, 220, 394, 520,
}

var timesItalicWidths = [95]uint16{
	250, 333, 420, 500, 500, 833, 778, 214, 333, 333, 500, 675, 250, 333, 250, 278,
	500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 333, 333, 675, 675, 675, 500,
	920, 611, 611, 667, 722, 611, 611, 722, 722, 333, 444, 667, 556, 833, 667, 722,
	611, 722, 611, 500, 556, 722, 611, 833, 611, 556, 556, 389, 278, 389, 422, 500,
	333, 500, 500, 444, 500, 444, 278, 500, 500, 278, 278, 444, 278, 722, 500, 500,
	500, 500, 389, 389, 278, 500, 444, 667, 444, 444, 389, 400, 275, 400, 541,
}

var winAnsiGlyphWidth = map[byte]uint16{
	0x80: 556, 0x82: 222, 0x83: 556, 0x84: 333, 0x85: 1000,
	0x86: 556, 0x87: 556, 0x88: 333, 0x89: 1000, 0x8a: 667,
	0x8b: 333, 0x8c: 1000, 0x8e: 611, 0x91: 222, 0x92: 222,
	0x93: 333, 0x94: 333, 0x95: 350, 0x96: 556, 0x97: 1000,
	0x98: 333, 0x99: 1000, 0x9a: 500, 0x9b: 333, 0x9c: 944,
	0x9e: 500, 0x9f: 667, 0xa0: 278, 0xa9: 737, 0xae: 737,
	0xb0: 400, 0xb1: 549, 0xd7: 584, 0xf7: 549,
}

var winAnsiExtra = map[rune]byte{
	'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85,
	'†': 0x86, '‡': 0x87, 'ˆ': 0x88, '‰': 0x89, 'Š': 0x8a,
	'‹': 0x8b, 'Œ': 0x8c, 'Ž': 0x8e, '‘': 0x91, '’': 0x92,
	'“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97,
	'˜': 0x98, '™': 0x99, 'š': 0x9a, '›': 0x9b, 'œ': 0x9c,
	'ž': 0x9e, 'Ÿ': 0x9f,
}

var unicodeASCIIFallback = map[rune]string{
	'→': "->", '←': "<-", '↔': "<->", '⇒': "=>",
	'✓': "[x]", '✔': "[x]", '✗': "[ ]", '✘': "[ ]", '☐': "[ ]", '☑': "[x]",
	'≥': ">=", '≤': "<=", '≠': "!=", '≈': "~=", '∞': "inf",
	'−': "-", '⋅': "*", '∙': "*", '◦': "o", '▪': "-", '▫': "-",
	'─': "-", '━': "-", '│': "|", '┃': "|", '┌': "+", '┐': "+", '└': "+", '┘': "+",
	'\u00a0': " ", '\u200b': "", '\ufeff': "",
}

func toWinAnsiBytes(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			out = append(out, ' ')
			continue
		}
		if r >= 0x20 && r <= 0x7e {
			out = append(out, byte(r))
			continue
		}
		if b, ok := winAnsiExtra[r]; ok {
			out = append(out, b)
			continue
		}
		if r >= 0xa0 && r <= 0xff {
			out = append(out, byte(r))
			continue
		}
		if fb, ok := unicodeASCIIFallback[r]; ok {
			out = append(out, fb...)
			continue
		}
		if unicode.IsSpace(r) {
			out = append(out, ' ')
			continue
		}
		out = append(out, '?')
	}
	return out
}

func pdfEscapeWinAnsi(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw) + 8)
	b.WriteByte('(')
	for _, c := range raw {
		switch c {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			if c >= 0x20 && c != 0x7f {
				b.WriteByte(c)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	b.WriteByte(')')
	return b.String()
}

func selectFontRef(family string, bold, italic bool) string {
	base := 1
	switch family {
	case "mono":
		base = 5
	case "serif":
		base = 9
	}
	off := 0
	if bold && italic {
		off = 3
	} else if bold {
		off = 1
	} else if italic {
		off = 2
	}
	return fmt.Sprintf("F%d", base+off)
}

func (w *streamingPDFWriter) resolveFont(st pdfElemStyle, bold, italic bool) (ref string, ttf *parsedTTF) {
	if w != nil && w.fonts != nil && st.customFont != "" {
		if t := w.fonts.resolve(st.customFont, bold, italic); t != nil {
			return w.fonts.assignAlias(t), t
		}
	}
	return selectFontRef(st.fontFamily, bold, italic), nil
}

func measureTextWidth(text, family string, bold, italic bool, ttf *parsedTTF, size float64) float64 {
	wb := toWinAnsiBytes(text)
	if ttf != nil {
		total := 0
		for _, c := range wb {
			if c >= 32 {
				total += int(ttf.widths[c-32])
			} else {
				total += int(ttf.widths[0])
			}
		}
		return (float64(total) / 1000.0) * size
	}
	if family == "mono" {
		return float64(len(wb)) * 0.6 * size
	}
	total := 0
	for _, c := range wb {
		if c >= 32 && c <= 126 {
			idx := c - 32
			switch {
			case family == "serif" && bold:
				total += int(timesBoldWidths[idx])
			case family == "serif" && italic:
				total += int(timesItalicWidths[idx])
			case family == "serif":
				total += int(timesWidths[idx])
			case bold:
				total += int(helveticaBoldWidths[idx])
			default:
				total += int(helveticaWidths[idx])
			}
		} else if gw, ok := winAnsiGlyphWidth[c]; ok {
			total += int(gw)
		} else {
			total += 556
		}
	}
	return (float64(total) / 1000.0) * size
}

// --- Inline Markdown Tokenizer ---

type textSpan struct {
	text     string
	bold     bool
	italic   bool
	code     bool
	strike   bool
	link     string
	mathExpr string
}

var mdInlineCleanRe = regexp.MustCompile(
	"`([^`\\n]+)`" +
		`|\\\(([^\n]+?)\\\)` +
		`|\$([^\s$\n][^$\n]*?[^\s$\n]|[^\s$\n])\$` +
		`|\[([^\]]+)\]\(([^)]+)\)` +
		`|\*\*\*([^\*\n]+)\*\*\*` +
		`|\*\*([^\*\n]+)\*\*` +
		`|__([^_\n]+)__` +
		`|~~([^~\n]+)~~` +
		`|\*([^\*\n]+)\*`,
)

func isLikelyCurrencyOnly(s string) bool {
	hasDigit := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if r == '.' || r == ',' {
			continue
		}
		return false
	}
	return hasDigit
}

func tokenizeInline(line string) []textSpan {
	if line == "" {
		return nil
	}
	matches := mdInlineCleanRe.FindAllStringSubmatchIndex(line, -1)
	if len(matches) == 0 {
		return []textSpan{{text: line}}
	}
	var out []textSpan
	cursor := 0
	for _, m := range matches {
		if m[0] > cursor {
			out = append(out, textSpan{text: line[cursor:m[0]]})
		}
		switch {
		case m[2] >= 0:
			out = append(out, textSpan{text: line[m[2]:m[3]], code: true})
		case m[4] >= 0:
			out = append(out, textSpan{text: line[m[4]:m[5]], mathExpr: line[m[4]:m[5]]})
		case m[6] >= 0:
			expr := line[m[6]:m[7]]
			if isLikelyCurrencyOnly(expr) {
				out = append(out, textSpan{text: "$" + expr + "$"})
			} else {
				out = append(out, textSpan{text: expr, mathExpr: expr})
			}
		case m[8] >= 0:
			out = append(out, textSpan{text: line[m[8]:m[9]], link: strings.TrimSpace(line[m[10]:m[11]])})
		case m[12] >= 0:
			out = append(out, textSpan{text: line[m[12]:m[13]], bold: true, italic: true})
		case m[14] >= 0:
			out = append(out, textSpan{text: line[m[14]:m[15]], bold: true})
		case m[16] >= 0:
			out = append(out, textSpan{text: line[m[16]:m[17]], bold: true})
		case m[18] >= 0:
			out = append(out, textSpan{text: line[m[18]:m[19]], strike: true})
		case m[20] >= 0:
			out = append(out, textSpan{text: line[m[20]:m[21]], italic: true})
		}
		cursor = m[1]
	}
	if cursor < len(line) {
		out = append(out, textSpan{text: line[cursor:]})
	}
	return out
}

type wordChunk struct {
	text       string
	bold       bool
	italic     bool
	code       bool
	strike     bool
	link       string
	space      bool
	width      float64
	math       *mathBox
	shaped     *pdfShapedRun
	useBuiltin bool
}

func (w *streamingPDFWriter) wrapSpans(spans []textSpan, st pdfElemStyle, baseBold, baseItalic bool, codeSize, maxW float64) [][]wordChunk {
	var tokens []wordChunk
	for _, sp := range spans {
		if sp.mathExpr != "" {
			mb := layoutInlineMath(sp.mathExpr, st.fontSize)
			tokens = append(tokens, wordChunk{text: sp.mathExpr, width: mb.w, math: mb})
			continue
		}
		fam := st.fontFamily
		sz := st.fontSize
		b := baseBold || sp.bold
		it := baseItalic || sp.italic
		var ttf *parsedTTF
		family := st.customFont
		if sp.code {
			fam = "mono"
			sz = codeSize
			family = w.style.codeInline.customFont
			if w != nil && w.fonts != nil && w.style.codeInline.customFont != "" {
				ttf = w.fonts.resolve(w.style.codeInline.customFont, b, it)
			}
		} else {
			_, ttf = w.resolveFont(st, b, it)
		}
		parts := splitPreserveSpaces(sp.text)
		for _, pt := range parts {
			for _, chunk := range w.splitPDFText(pt, ttf, family) {
				chunk.bold, chunk.italic, chunk.code, chunk.strike, chunk.link = b, it, sp.code, sp.strike, sp.link
				chunk.space = chunk.text == " "
				measureFont := ttf
				if chunk.useBuiltin {
					measureFont = nil
				}
				chunk.width = measureTextWidth(chunk.text, fam, b, it, measureFont, sz)
				if run := chunk.shaped; run != nil {
					chunk.width = float64(run.width) * sz / float64(run.face.UnitsPerEm())
				}
				if sp.code && !chunk.space {
					chunk.width += 3.0
				}
				tokens = append(tokens, chunk)
			}
		}
	}

	var lines [][]wordChunk
	var cur []wordChunk
	curW := 0.0

	flush := func() {
		for len(cur) > 0 && cur[len(cur)-1].space {
			cur = cur[:len(cur)-1]
		}
		lines = append(lines, cur)
		cur = nil
		curW = 0
	}

	for _, tok := range tokens {
		if tok.space && len(cur) == 0 {
			continue
		}
		if curW+tok.width > maxW && len(cur) > 0 && !tok.space {
			flush()
		}
		if tok.shaped != nil && tok.width > maxW {
			size := st.fontSize
			if tok.code {
				size = codeSize
			}
			pieces := splitWideShapedChunk(tok, size, maxW)
			for i, piece := range pieces {
				cur = append(cur, piece)
				curW += piece.width
				if i+1 < len(pieces) {
					flush()
				}
			}
			continue
		}
		if tok.width > maxW && !tok.space && tok.math == nil && tok.shaped == nil {
			fam := st.fontFamily
			sz := st.fontSize
			var ttf *parsedTTF
			if tok.code {
				fam = "mono"
				sz = codeSize
			} else if !tok.useBuiltin {
				_, ttf = w.resolveFont(st, tok.bold, tok.italic)
			}
			var piece strings.Builder
			for _, r := range tok.text {
				cand := piece.String() + string(r)
				if measureTextWidth(cand, fam, tok.bold, tok.italic, ttf, sz) > maxW && piece.Len() > 0 {
					pw := measureTextWidth(piece.String(), fam, tok.bold, tok.italic, ttf, sz)
					cur = append(cur, wordChunk{text: piece.String(), bold: tok.bold, italic: tok.italic, code: tok.code, strike: tok.strike, link: tok.link, width: pw, useBuiltin: tok.useBuiltin})
					flush()
					piece.Reset()
				}
				piece.WriteRune(r)
			}
			if piece.Len() > 0 {
				pw := measureTextWidth(piece.String(), fam, tok.bold, tok.italic, ttf, sz)
				cur = append(cur, wordChunk{text: piece.String(), bold: tok.bold, italic: tok.italic, code: tok.code, strike: tok.strike, link: tok.link, width: pw, useBuiltin: tok.useBuiltin})
				curW = pw
			}
			continue
		}
		cur = append(cur, tok)
		curW += tok.width
	}
	if len(cur) > 0 || len(lines) == 0 {
		flush()
	}
	return lines
}

func coalesceLineChunks(line []wordChunk) []wordChunk {
	if len(line) <= 1 {
		return line
	}
	out := make([]wordChunk, 0, len(line))
	for _, ch := range line {
		if len(out) > 0 {
			prev := &out[len(out)-1]
			canMerge := !prev.code && !ch.code &&
				prev.shaped == nil && ch.shaped == nil &&
				prev.useBuiltin == ch.useBuiltin &&
				prev.math == nil && ch.math == nil &&
				prev.bold == ch.bold &&
				prev.italic == ch.italic &&
				prev.strike == ch.strike &&
				prev.link == ch.link
			if canMerge {
				prev.text += ch.text
				prev.width += ch.width
				prev.space = false
				continue
			}
		}
		out = append(out, ch)
	}
	return out
}

func splitPreserveSpaces(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range s {
		if r == ' ' || r == '\t' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			if len(out) == 0 || out[len(out)-1] != " " {
				out = append(out, " ")
			}
		} else {
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// --- Image Decoding, Downscaling & Streaming PDF Writer ---

type pdfLinkAnnot struct {
	x1, y1, x2, y2 float64
	url            string
}

type pdfImageRef struct {
	objID int
	alias string
	w     int
	h     int
}

type bufferedPage struct {
	streamComp []byte
	annots     []pdfLinkAnnot
	imgs       []pdfImageRef
}

type streamingPDFWriter struct {
	f              *os.File
	bw             *bufio.Writer
	offset         int64
	offsets        map[int]int64
	nextObjID      int
	style          pdfStyleSheet
	lowMem         bool
	fonts          *fontResolver
	unicodePages   []*pdfGlyphPage
	missingUnicode bool
	pages          []bufferedPage
	imgCache       map[string]pdfImageRef
	imgSeq         int

	pageStream bytes.Buffer
	pageAnnots []pdfLinkAnnot
	pageImgs   []pdfImageRef
	pageImgSet map[string]bool
	curY       float64
	pageCount  int
}

func newStreamingPDFWriter(tmpPath string, style pdfStyleSheet, lowMem bool, fonts *fontResolver) (*streamingPDFWriter, error) {
	f, err := os.Create(tmpPath)
	if err != nil {
		return nil, err
	}
	w := &streamingPDFWriter{
		f:         f,
		bw:        bufio.NewWriterSize(f, 32*1024),
		offsets:   map[int]int64{},
		nextObjID: 16, // 1=Catalog, 2=Pages, 3..14=Standard Fonts, 15=Symbol
		style:     style,
		lowMem:    lowMem,
		fonts:     fonts,
		imgCache:  map[string]pdfImageRef{},
	}
	if err := w.writeRaw("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n"); err != nil {
		_ = f.Close()
		return nil, err
	}
	fontNames := []string{
		"Helvetica", "Helvetica-Bold", "Helvetica-Oblique", "Helvetica-BoldOblique",
		"Courier", "Courier-Bold", "Courier-Oblique", "Courier-BoldOblique",
		"Times-Roman", "Times-Bold", "Times-Italic", "Times-BoldItalic",
	}
	for i, fn := range fontNames {
		objID := 3 + i
		body := fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /%s /Encoding /WinAnsiEncoding >>", fn)
		if err := w.writeObject(objID, []byte(body)); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	if err := w.writeObject(15, []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Symbol >>")); err != nil {
		_ = f.Close()
		return nil, err
	}
	w.startNewPage()
	return w, nil
}

func (w *streamingPDFWriter) writeRaw(s string) error {
	n, err := w.bw.WriteString(s)
	w.offset += int64(n)
	return err
}

func (w *streamingPDFWriter) writeBytes(b []byte) error {
	n, err := w.bw.Write(b)
	w.offset += int64(n)
	return err
}

func (w *streamingPDFWriter) writeObject(id int, body []byte) error {
	w.offsets[id] = w.offset
	if err := w.writeRaw(fmt.Sprintf("%d 0 obj\n", id)); err != nil {
		return err
	}
	if err := w.writeBytes(body); err != nil {
		return err
	}
	return w.writeRaw("\nendobj\n")
}

func (w *streamingPDFWriter) compressBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	lvl := zlib.DefaultCompression
	if w.lowMem {
		lvl = zlib.BestSpeed
	}
	zw, err := zlib.NewWriterLevel(&buf, lvl)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (w *streamingPDFWriter) contentWidth() float64 {
	cw := w.style.pageW - w.style.marginLeft - w.style.marginRight
	if cw < 72 {
		return 72
	}
	return cw
}

func (w *streamingPDFWriter) startNewPage() {
	if w.pageCount > 0 {
		_ = w.flushCurrentPage()
	}
	w.pageCount++
	w.pageStream.Reset()
	w.pageAnnots = nil
	w.pageImgs = nil
	w.pageImgSet = map[string]bool{}
	w.curY = w.style.pageH - w.style.marginTop

	if w.style.pageBg.set {
		w.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f rg 0 0 %.2f %.2f re f Q\n",
			w.style.pageBg.r, w.style.pageBg.g, w.style.pageBg.b, w.style.pageW, w.style.pageH))
	}
}

func (w *streamingPDFWriter) ensureSpace(neededH float64) {
	if w.curY-neededH < w.style.marginBot {
		w.startNewPage()
	}
}

func (w *streamingPDFWriter) flushCurrentPage() error {
	if w.style.showFooter {
		footerTxt := fmt.Sprintf("%d", w.pageCount)
		fRef, fTTF := w.resolveFont(w.style.body, false, false)
		fw := measureTextWidth(footerTxt, w.style.body.fontFamily, false, false, fTTF, 8.5)
		fx := (w.style.pageW - fw) / 2.0
		fy := math.Max(16, w.style.marginBot*0.45)
		w.pageStream.WriteString(fmt.Sprintf("BT /%s 8.5 Tf 0.45 0.48 0.54 rg %.2f %.2f Td %s Tj ET\n",
			fRef, fx, fy, pdfEscapeWinAnsi(toWinAnsiBytes(footerTxt))))
	}

	comp, err := w.compressBytes(w.pageStream.Bytes())
	if err != nil {
		return err
	}
	w.pages = append(w.pages, bufferedPage{
		streamComp: comp,
		annots:     append([]pdfLinkAnnot(nil), w.pageAnnots...),
		imgs:       append([]pdfImageRef(nil), w.pageImgs...),
	})
	return nil
}

func (w *streamingPDFWriter) finish() error {
	if err := w.flushCurrentPage(); err != nil {
		_ = w.f.Close()
		return err
	}

	customFontIDs, err := w.writeEmbeddedFonts()
	if err != nil {
		_ = w.f.Close()
		return err
	}
	if err := w.writeUnicodeFonts(customFontIDs); err != nil {
		_ = w.f.Close()
		return err
	}

	var fontDictBuf strings.Builder
	fontDictBuf.WriteString("<< ")
	for i := 0; i < 13; i++ {
		fontDictBuf.WriteString(fmt.Sprintf("/F%d %d 0 R ", i+1, 3+i))
	}
	for alias, objID := range customFontIDs {
		fontDictBuf.WriteString(fmt.Sprintf("/%s %d 0 R ", alias, objID))
	}
	fontDictBuf.WriteString(">>")
	fontDictStr := fontDictBuf.String()

	var pageObjIDs []int
	for _, pg := range w.pages {
		contentID := w.nextObjID
		w.nextObjID++
		w.offsets[contentID] = w.offset
		if err := w.writeRaw(fmt.Sprintf("%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", contentID, len(pg.streamComp))); err != nil {
			_ = w.f.Close()
			return err
		}
		if err := w.writeBytes(pg.streamComp); err != nil {
			_ = w.f.Close()
			return err
		}
		if err := w.writeRaw("\nendstream\nendobj\n"); err != nil {
			_ = w.f.Close()
			return err
		}

		var annotIDs []int
		for _, an := range pg.annots {
			aID := w.nextObjID
			w.nextObjID++
			escURI := pdfEscapeWinAnsi([]byte(an.url))
			aBody := fmt.Sprintf("<< /Type /Annot /Subtype /Link /Rect [%.2f %.2f %.2f %.2f] /Border [0 0 0] /A << /S /URI /URI %s >> >>",
				an.x1, an.y1, an.x2, an.y2, escURI)
			if err := w.writeObject(aID, []byte(aBody)); err != nil {
				_ = w.f.Close()
				return err
			}
			annotIDs = append(annotIDs, aID)
		}

		var resBuf strings.Builder
		resBuf.WriteString("<< /Font ")
		resBuf.WriteString(fontDictStr)
		if len(pg.imgs) > 0 {
			resBuf.WriteString(" /XObject << ")
			for _, im := range pg.imgs {
				resBuf.WriteString(fmt.Sprintf("/%s %d 0 R ", im.alias, im.objID))
			}
			resBuf.WriteString(">>")
		}
		resBuf.WriteString(" >>")

		annotStr := ""
		if len(annotIDs) > 0 {
			var ab strings.Builder
			ab.WriteString(" /Annots [")
			for _, aid := range annotIDs {
				ab.WriteString(fmt.Sprintf("%d 0 R ", aid))
			}
			ab.WriteByte(']')
			annotStr = ab.String()
		}

		pageID := w.nextObjID
		w.nextObjID++
		pageBody := fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources %s /Contents %d 0 R%s >>",
			w.style.pageW, w.style.pageH, resBuf.String(), contentID, annotStr)
		if err := w.writeObject(pageID, []byte(pageBody)); err != nil {
			_ = w.f.Close()
			return err
		}
		pageObjIDs = append(pageObjIDs, pageID)
	}

	if err := w.writeObject(1, []byte("<< /Type /Catalog /Pages 2 0 R >>")); err != nil {
		_ = w.f.Close()
		return err
	}
	var kids strings.Builder
	kids.WriteString("[ ")
	for _, pid := range pageObjIDs {
		kids.WriteString(fmt.Sprintf("%d 0 R ", pid))
	}
	kids.WriteByte(']')
	pagesBody := fmt.Sprintf("<< /Type /Pages /Kids %s /Count %d >>", kids.String(), len(pageObjIDs))
	if err := w.writeObject(2, []byte(pagesBody)); err != nil {
		_ = w.f.Close()
		return err
	}

	xrefOff := w.offset
	if err := w.writeRaw(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", w.nextObjID)); err != nil {
		_ = w.f.Close()
		return err
	}
	for id := 1; id < w.nextObjID; id++ {
		if err := w.writeRaw(fmt.Sprintf("%010d 00000 n \n", w.offsets[id])); err != nil {
			_ = w.f.Close()
			return err
		}
	}
	trailer := fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", w.nextObjID, xrefOff)
	if err := w.writeRaw(trailer); err != nil {
		_ = w.f.Close()
		return err
	}
	if err := w.bw.Flush(); err != nil {
		_ = w.f.Close()
		return err
	}
	return w.f.Close()
}

func downscaleImageInt(src image.Image, maxDim, maxPixels int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return src
	}
	scale := 1.0
	if sw > maxDim {
		if s := float64(maxDim) / float64(sw); s < scale {
			scale = s
		}
	}
	if sh > maxDim {
		if s := float64(maxDim) / float64(sh); s < scale {
			scale = s
		}
	}
	if pixels := int64(sw) * int64(sh); pixels > int64(maxPixels) {
		if s := math.Sqrt(float64(maxPixels) / float64(pixels)); s < scale {
			scale = s
		}
	}
	if scale >= 0.99 {
		return src
	}
	dw := int(math.Max(1, math.Round(float64(sw)*scale)))
	dh := int(math.Max(1, math.Round(float64(sh)*scale)))
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))

	xRatio := (int64(sw) << 16) / int64(dw)
	yRatio := (int64(sh) << 16) / int64(dh)
	for y := 0; y < dh; y++ {
		sy := int((int64(y)*yRatio)>>16) + b.Min.Y
		if sy >= b.Max.Y {
			sy = b.Max.Y - 1
		}
		for x := 0; x < dw; x++ {
			sx := int((int64(x)*xRatio)>>16) + b.Min.X
			if sx >= b.Max.X {
				sx = b.Max.X - 1
			}
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

func (w *streamingPDFWriter) embedImage(absPath string) (pdfImageRef, error) {
	if cached, ok := w.imgCache[absPath]; ok {
		if !w.pageImgSet[cached.alias] {
			w.pageImgSet[cached.alias] = true
			w.pageImgs = append(w.pageImgs, cached)
		}
		return cached, nil
	}

	f, err := os.Open(absPath)
	if err != nil {
		return pdfImageRef{}, err
	}
	src, _, decErr := image.Decode(f)
	_ = f.Close()
	if decErr != nil {
		return pdfImageRef{}, decErr
	}

	maxDim, maxPix := 2400, 4_000_000
	if w.lowMem {
		maxDim, maxPix = 1200, 1_200_000
		runtime.Gosched()
	}
	src = downscaleImageInt(src, maxDim, maxPix)
	b := src.Bounds()
	iw, ih := b.Dx(), b.Dy()
	if iw <= 0 || ih <= 0 {
		return pdfImageRef{}, fmt.Errorf("empty image")
	}

	rgb := make([]byte, iw*ih*3)
	var alpha []byte
	hasAlpha := false

	idxRGB := 0
	idxA := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r16, g16, b16, a16 := src.At(x, y).RGBA()
			if a16 < 0xffff && !hasAlpha {
				hasAlpha = true
				alpha = make([]byte, iw*ih)
				for k := 0; k < idxA; k++ {
					alpha[k] = 255
				}
			}
			if a16 == 0 {
				rgb[idxRGB] = 255
				rgb[idxRGB+1] = 255
				rgb[idxRGB+2] = 255
			} else if a16 < 0xffff {
				rgb[idxRGB] = uint8((r16 * 255) / a16)
				rgb[idxRGB+1] = uint8((g16 * 255) / a16)
				rgb[idxRGB+2] = uint8((b16 * 255) / a16)
			} else {
				rgb[idxRGB] = uint8(r16 >> 8)
				rgb[idxRGB+1] = uint8(g16 >> 8)
				rgb[idxRGB+2] = uint8(b16 >> 8)
			}
			if hasAlpha {
				alpha[idxA] = uint8(a16 >> 8)
			}
			idxRGB += 3
			idxA++
		}
	}
	src = nil

	smaskID := 0
	if hasAlpha {
		compA, err := w.compressBytes(alpha)
		alpha = nil
		if err != nil {
			return pdfImageRef{}, err
		}
		smaskID = w.nextObjID
		w.nextObjID++
		w.offsets[smaskID] = w.offset
		hdr := fmt.Sprintf("%d 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Length %d /Filter /FlateDecode >>\nstream\n",
			smaskID, iw, ih, len(compA))
		if err := w.writeRaw(hdr); err != nil {
			return pdfImageRef{}, err
		}
		if err := w.writeBytes(compA); err != nil {
			return pdfImageRef{}, err
		}
		if err := w.writeRaw("\nendstream\nendobj\n"); err != nil {
			return pdfImageRef{}, err
		}
	}

	compRGB, err := w.compressBytes(rgb)
	rgb = nil
	if err != nil {
		return pdfImageRef{}, err
	}

	imgID := w.nextObjID
	w.nextObjID++
	w.imgSeq++
	alias := fmt.Sprintf("Im%d", w.imgSeq)

	smaskRef := ""
	if smaskID > 0 {
		smaskRef = fmt.Sprintf(" /SMask %d 0 R", smaskID)
	}
	w.offsets[imgID] = w.offset
	hdr := fmt.Sprintf("%d 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8%s /Length %d /Filter /FlateDecode >>\nstream\n",
		imgID, iw, ih, smaskRef, len(compRGB))
	if err := w.writeRaw(hdr); err != nil {
		return pdfImageRef{}, err
	}
	if err := w.writeBytes(compRGB); err != nil {
		return pdfImageRef{}, err
	}
	if err := w.writeRaw("\nendstream\nendobj\n"); err != nil {
		return pdfImageRef{}, err
	}

	if w.lowMem {
		runtime.GC()
		runtime.Gosched()
	}

	ref := pdfImageRef{objID: imgID, alias: alias, w: iw, h: ih}
	w.imgCache[absPath] = ref
	w.pageImgSet[alias] = true
	w.pageImgs = append(w.pageImgs, ref)
	return ref, nil
}

// --- Layout & Drawing Helpers ---

func effLineHeight(st pdfElemStyle) float64 {
	if st.lineHeight <= 0 {
		return st.fontSize * 1.4
	}
	if st.lineHeight <= 4.0 {
		return st.fontSize * st.lineHeight
	}
	return st.lineHeight
}

func (w *streamingPDFWriter) drawRect(x, y, rw, rh float64, fill, stroke pdfColor, strokeW float64) {
	if !fill.set && !stroke.set {
		return
	}
	w.pageStream.WriteString("q ")
	if fill.set {
		w.pageStream.WriteString(fmt.Sprintf("%.3f %.3f %.3f rg ", fill.r, fill.g, fill.b))
	}
	if stroke.set {
		w.pageStream.WriteString(fmt.Sprintf("%.3f %.3f %.3f RG %.2f w ", stroke.r, stroke.g, stroke.b, strokeW))
	}
	op := "f"
	if fill.set && stroke.set {
		op = "B"
	} else if stroke.set {
		op = "S"
	}
	w.pageStream.WriteString(fmt.Sprintf("%.2f %.2f %.2f %.2f re %s Q\n", x, y, rw, rh, op))
}

func (w *streamingPDFWriter) drawLine(x1, y1, x2, y2 float64, c pdfColor, lw float64) {
	w.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l S Q\n",
		c.r, c.g, c.b, lw, x1, y1, x2, y2))
}

func (w *streamingPDFWriter) drawWrappedLines(lines [][]wordChunk, x, maxW float64, st pdfElemStyle, forceBold, forceItalic bool) {
	lh := effLineHeight(st)
	codeSz := w.style.codeInline.fontSize
	if codeSz <= 0 {
		codeSz = st.fontSize * 0.9
	}

	for _, rawLine := range lines {
		line := coalesceLineChunks(rawLine)
		lineAsc := st.fontSize * 0.85
		lineDesc := st.fontSize * 0.25
		lineAdvance := lh
		for _, ch := range line {
			if ch.math != nil {
				if ch.math.ascent > lineAsc {
					lineAsc = ch.math.ascent
				}
				if ch.math.descent > lineDesc {
					lineDesc = ch.math.descent
				}
			}
			if run := ch.shaped; run != nil {
				scale := st.fontSize / float64(run.face.UnitsPerEm())
				lineAsc = math.Max(lineAsc, float64(run.face.Ascent())*scale)
				lineDesc = math.Max(lineDesc, -float64(run.face.Descent())*scale)
			}
		}
		if lineAsc+lineDesc+2.0 > lineAdvance {
			lineAdvance = lineAsc + lineDesc + 2.0
		}
		w.ensureSpace(lineAdvance)

		lineW := 0.0
		for _, ch := range line {
			lineW += ch.width
		}
		startX := x
		switch st.align {
		case "center":
			if lineW < maxW {
				startX = x + (maxW-lineW)/2.0
			}
		case "right":
			if lineW < maxW {
				startX = x + (maxW - lineW)
			}
		}

		baseY := w.curY - lineAsc
		curX := startX
		positions := pdfBidiChunkPositions(line, startX)
		for i, ch := range line {
			if positions != nil {
				curX = positions[i]
			}
			if ch.math != nil {
				if ch.math.draw != nil {
					ch.math.draw(w, curX, baseY, st.color)
				}
				curX += ch.width
				continue
			}
			if ch.space && ch.text == " " {
				curX += ch.width
				continue
			}
			sz := st.fontSize
			col := st.color
			isBold := forceBold || ch.bold
			isItalic := forceItalic || ch.italic
			var fRef string
			if ch.code {
				sz = codeSz
				if w.style.codeInline.color.set {
					col = w.style.codeInline.color
				}
				if w.style.codeInline.bgColor.set {
					w.drawRect(curX, baseY-sz*0.22, ch.width, sz*1.18, w.style.codeInline.bgColor, pdfColor{}, 0)
				}
				if w.fonts != nil && w.style.codeInline.customFont != "" {
					if t := w.fonts.resolve(w.style.codeInline.customFont, isBold, isItalic); t != nil {
						fRef = w.fonts.assignAlias(t)
					}
				}
				if fRef == "" {
					fRef = selectFontRef("mono", isBold, isItalic)
				}
			} else {
				fRef, _ = w.resolveFont(st, isBold, isItalic)
			}
			if ch.useBuiltin {
				family := st.fontFamily
				if ch.code {
					family = "mono"
				}
				fRef = selectFontRef(family, isBold, isItalic)
			}
			if ch.link != "" && w.style.link.color.set {
				col = w.style.link.color
			}
			tx := curX
			if ch.code {
				tx += 1.5
			}
			if ch.shaped != nil {
				w.drawShapedText(ch.shaped, ch.text, tx, baseY, sz, col)
			} else {
				w.drawWinAnsiText(fRef, ch.text, tx, baseY, sz, col)
			}
			if ch.link != "" {
				w.drawLine(curX, baseY-1.5, curX+ch.width, baseY-1.5, col, 0.6)
				w.pageAnnots = append(w.pageAnnots, pdfLinkAnnot{
					x1: curX, y1: baseY - 2, x2: curX + ch.width, y2: baseY + sz,
					url: ch.link,
				})
			}
			if ch.strike {
				w.drawLine(curX, baseY+sz*0.32, curX+ch.width, baseY+sz*0.32, col, 0.7)
			}
			curX += ch.width
		}
		w.curY -= lineAdvance
	}
}

// --- Markdown Block Rendering ---

var (
	mdImageRe       = regexp.MustCompile(`^!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)\s*$`)
	htmlImgRe       = regexp.MustCompile(`(?i)^<img\s+[^>]*src=["']([^"']+)["'][^>]*>\s*$`)
	mdOrdListRe     = regexp.MustCompile(`^(\s*)(\d+)\.\s+(.*)$`)
	mdUnordListRe   = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdTableSepLine  = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?$`)
	mdPageBreakLine = regexp.MustCompile(`(?i)^(?:<!--\s*pagebreak\s*-->|\\newpage|<div[^>]*page-break[^>]*>\s*</div>)\s*$`)
)

func resolveImageSafePath(workspaceDir, mdBaseDir, rawLink string) (string, error) {
	clean := strings.TrimSpace(rawLink)
	clean = strings.Trim(clean, "<>")
	if dec, err := url.PathUnescape(clean); err == nil {
		clean = dec
	}
	if strings.HasPrefix(strings.ToLower(clean), "http://") || strings.HasPrefix(strings.ToLower(clean), "https://") || strings.HasPrefix(strings.ToLower(clean), "data:") {
		return "", fmt.Errorf("remote/data URI images are not supported offline: %s", rawLink)
	}
	if mdBaseDir != "" && !filepath.IsAbs(clean) {
		cand := filepath.Join(mdBaseDir, clean)
		if sp, _, err := GetSafePath(workspaceDir, cand); err == nil {
			if st, sErr := os.Stat(sp); sErr == nil && !st.IsDir() {
				return sp, nil
			}
		}
	}
	sp, _, err := GetSafePath(workspaceDir, clean)
	if err != nil {
		return "", err
	}
	st, sErr := os.Stat(sp)
	if sErr != nil {
		return "", sErr
	}
	if st.IsDir() {
		return "", fmt.Errorf("image path is a directory")
	}
	return sp, nil
}

func splitMDTableRow(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	raw := strings.Split(t, "|")
	cells := make([]string, len(raw))
	for i, c := range raw {
		cells[i] = strings.TrimSpace(c)
	}
	return cells
}

func isMDTableRow(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "|") && strings.Count(t, "|") >= 2
}

func renderMarkdownToPDFCore(
	ctx context.Context,
	workspaceDir, markdown, markdownPath, outputPath, cssPath string,
	languages []string,
	lowMem bool,
	logFn func(string),
) (string, error) {
	mdText := markdown
	mdBaseDir := workspaceDir
	if strings.TrimSpace(markdownPath) != "" {
		sp, _, err := GetSafePath(workspaceDir, markdownPath)
		if err != nil {
			return "", err
		}
		raw, err := os.ReadFile(sp)
		if err != nil {
			return "", fmt.Errorf("read markdown file: %w", err)
		}
		mdText = string(raw)
		mdBaseDir = filepath.Dir(sp)
	}
	if strings.TrimSpace(mdText) == "" {
		return "", fmt.Errorf("provide either non-empty 'markdown' or 'markdown_path'")
	}

	outRel := strings.TrimSpace(outputPath)
	if outRel == "" {
		if strings.TrimSpace(markdownPath) != "" {
			ext := filepath.Ext(markdownPath)
			outRel = strings.TrimSuffix(markdownPath, ext) + ".pdf"
		} else {
			outRel = "output.pdf"
		}
	}
	if !strings.EqualFold(filepath.Ext(outRel), ".pdf") {
		outRel += ".pdf"
	}
	safeOut, dispOut, err := GetSafePath(workspaceDir, outRel)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(safeOut), 0o755); err != nil {
		return "", err
	}

	styleName := "default"
	style := defaultPDFStyleSheet()
	if strings.TrimSpace(cssPath) != "" {
		sp, dp, err := GetSafePath(workspaceDir, cssPath)
		if err != nil {
			return "", err
		}
		rawCSS, err := os.ReadFile(sp)
		if err != nil {
			return "", fmt.Errorf("read css_path '%s': %w", dp, err)
		}
		style = parsePDFStyleCSS(string(rawCSS))
		styleName = filepath.ToSlash(dp)
	} else {
		defCSS := filepath.Join(workspaceDir, "pdfstyle.css")
		if rawCSS, err := os.ReadFile(defCSS); err == nil {
			style = parsePDFStyleCSS(string(rawCSS))
			styleName = "pdfstyle.css"
		}
	}

	if logFn != nil {
		logFn("Rendering PDF: " + filepath.ToSlash(dispOut))
	}
	debuglog.Log("mkpdf.start out=%s style=%s lowMem=%v", dispOut, styleName, lowMem)

	fonts := newFontResolver(ctx, workspaceDir, style.fontFaces, style.importURLs, lowMem)
	fonts.unicodeFonts().noto.cjk = notoCJKHint(mdText)
	fonts.unicodeFonts().noto.cjkLanguages = notoCJKLanguageFamilies(languages)
	tmpPDF := safeOut + ".tmp"
	w, err := newStreamingPDFWriter(tmpPDF, style, lowMem, fonts)
	if err != nil {
		return "", err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPDF)
		}
	}()

	norm := strings.ReplaceAll(mdText, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	cw := w.contentWidth()
	imgCount := 0
	var imgWarnings []string

	renderImageLine := func(rawLink, alt string) {
		absImg, err := resolveImageSafePath(workspaceDir, mdBaseDir, rawLink)
		if err != nil {
			imgWarnings = append(imgWarnings, fmt.Sprintf("%s (%v)", rawLink, err))
			msg := fmt.Sprintf("[Image unavailable: %s]", rawLink)
			if alt != "" {
				msg = fmt.Sprintf("[Image '%s' unavailable: %s]", alt, rawLink)
			}
			w.drawWrappedLines(w.wrapSpans([]textSpan{{text: msg, italic: true}}, style.body, false, true, style.codeInline.fontSize, cw), w.style.marginLeft, cw, style.body, false, true)
			return
		}
		ref, err := w.embedImage(absImg)
		if err != nil {
			imgWarnings = append(imgWarnings, fmt.Sprintf("%s (%v)", rawLink, err))
			return
		}
		imgCount++

		maxW := cw
		if style.img.maxWidthPct > 0 && style.img.maxWidthPct <= 100 {
			maxW = cw * (style.img.maxWidthPct / 100.0)
		}
		if style.img.maxWidthPt > 0 && style.img.maxWidthPt < maxW {
			maxW = style.img.maxWidthPt
		}
		maxPageH := w.style.pageH - w.style.marginTop - w.style.marginBot - 12
		maxH := maxPageH
		if style.img.maxHeightPt > 0 && style.img.maxHeightPt < maxH {
			maxH = style.img.maxHeightPt
		}

		drawW := float64(ref.w) * 0.75
		drawH := float64(ref.h) * 0.75
		if drawW > maxW {
			s := maxW / drawW
			drawW *= s
			drawH *= s
		}
		if drawH > maxH {
			s := maxH / drawH
			drawW *= s
			drawH *= s
		}

		w.curY -= style.img.marginTop
		if w.curY-drawH < w.style.marginBot {
			w.startNewPage()
		}
		drawX := w.style.marginLeft
		switch style.img.align {
		case "center":
			if drawW < cw {
				drawX = w.style.marginLeft + (cw-drawW)/2.0
			}
		case "right":
			if drawW < cw {
				drawX = w.style.marginLeft + (cw - drawW)
			}
		}
		drawY := w.curY - drawH
		w.pageStream.WriteString(fmt.Sprintf("q %.2f 0 0 %.2f %.2f %.2f cm /%s Do Q\n", drawW, drawH, drawX, drawY, ref.alias))
		w.curY = drawY - style.img.marginBottom
	}

	renderCodeBlock := func(codeLines []string) {
		st := style.codeBlock
		pad := st.padding
		if pad <= 0 {
			pad = 6
		}
		lh := effLineHeight(st)
		innerW := math.Max(40, cw-pad*2)
		var wrapped []string
		for _, cl := range codeLines {
			clean := strings.ReplaceAll(cl, "\t", "    ")
			chunks := w.wrapSpans([]textSpan{{text: clean}}, st, false, false, st.fontSize, innerW)
			for _, chLine := range chunks {
				var sb strings.Builder
				for _, ch := range chLine {
					sb.WriteString(ch.text)
				}
				wrapped = append(wrapped, sb.String())
			}
		}
		if len(wrapped) == 0 {
			return
		}
		fRef, preferred := w.resolveFont(st, false, false)
		w.curY -= st.marginTop
		idx := 0
		for idx < len(wrapped) {
			availH := w.curY - w.style.marginBot - pad*2
			fit := int(availH / lh)
			if fit < 1 {
				w.startNewPage()
				availH = w.curY - w.style.marginBot - pad*2
				fit = int(math.Max(1, availH/lh))
			}
			end := idx + fit
			if end > len(wrapped) {
				end = len(wrapped)
			}
			chunk := wrapped[idx:end]
			boxH := float64(len(chunk))*lh + pad*2
			boxY := w.curY - boxH
			w.drawRect(w.style.marginLeft, boxY, cw, boxH, st.bgColor, st.borderColor, 0.5)
			w.curY -= pad
			for _, ln := range chunk {
				baseY := w.curY - st.fontSize*0.85
				x := w.style.marginLeft + pad
				for _, part := range w.splitPDFText(ln, preferred, st.customFont) {
					if run := part.shaped; run != nil {
						w.drawShapedText(run, part.text, x, baseY, st.fontSize, st.color)
						x += float64(run.width) * st.fontSize / float64(run.face.UnitsPerEm())
					} else {
						ref, measureFont := fRef, preferred
						if part.useBuiltin {
							ref, measureFont = selectFontRef(st.fontFamily, false, false), nil
						}
						w.drawWinAnsiText(ref, part.text, x, baseY, st.fontSize, st.color)
						x += measureTextWidth(part.text, st.fontFamily, false, false, measureFont, st.fontSize)
					}
				}
				w.curY -= lh
			}
			w.curY -= pad
			idx = end
		}
		w.curY -= st.marginBottom
	}

	renderTable := func(tblLines []string) {
		if len(tblLines) < 2 {
			return
		}
		headers := splitMDTableRow(tblLines[0])
		seps := splitMDTableRow(tblLines[1])
		numCols := len(headers)
		if numCols == 0 {
			return
		}
		aligns := make([]string, numCols)
		for c := 0; c < numCols; c++ {
			if c < len(seps) {
				s := strings.TrimSpace(seps[c])
				l, r := strings.HasPrefix(s, ":"), strings.HasSuffix(s, ":")
				if l && r {
					aligns[c] = "center"
				} else if r {
					aligns[c] = "right"
				} else {
					aligns[c] = "left"
				}
			} else {
				aligns[c] = "left"
			}
		}

		var rows [][]string
		for _, ln := range tblLines[2:] {
			cells := splitMDTableRow(ln)
			row := make([]string, numCols)
			for c := 0; c < numCols; c++ {
				if c < len(cells) {
					row[c] = cells[c]
				}
			}
			rows = append(rows, row)
		}

		tSt := style.table
		pad := tSt.padding
		if pad <= 0 {
			pad = 5
		}
		colW := cw / float64(numCols)
		cellInnerW := math.Max(20, colW-pad*2)

		measureRow := func(cells []string, isHdr bool) ([][][]wordChunk, float64) {
			st := style.body
			st.fontSize = style.td.fontSize
			st.lineHeight = tSt.lineHeight
			if st.fontSize <= 0 {
				st.fontSize = tSt.fontSize
			}
			if isHdr {
				st.fontSize = style.th.fontSize
				if st.fontSize <= 0 {
					st.fontSize = tSt.fontSize
				}
			}
			lh := effLineHeight(st)
			wrappedCells := make([][][]wordChunk, numCols)
			maxLines := 1
			for c := 0; c < numCols; c++ {
				wc := w.wrapSpans(tokenizeInline(cells[c]), st, isHdr, false, st.fontSize*0.9, cellInnerW)
				wrappedCells[c] = wc
				if len(wc) > maxLines {
					maxLines = len(wc)
				}
			}
			return wrappedCells, float64(maxLines)*lh + pad*2
		}

		drawRow := func(cells []string, isHdr bool, rowIdx int) {
			wrappedCells, rowH := measureRow(cells, isHdr)
			if w.curY-rowH < w.style.marginBot {
				w.startNewPage()
				if !isHdr {
					hdrCells, hdrH := measureRow(headers, true)
					w.ensureSpace(hdrH)
					topY := w.curY
					for c := 0; c < numCols; c++ {
						cx := w.style.marginLeft + float64(c)*colW
						w.drawRect(cx, topY-hdrH, colW, hdrH, style.th.bgColor, tSt.borderColor, 0.5)
						st := style.body
						st.fontSize = style.th.fontSize
						st.lineHeight = tSt.lineHeight
						st.color = style.th.color
						st.align = aligns[c]
						w.curY = topY - pad
						w.drawWrappedLines(hdrCells[c], cx+pad, cellInnerW, st, true, false)
					}
					w.curY = topY - hdrH
				}
			}
			topY := w.curY
			var bg pdfColor
			fg := style.td.color
			sz := style.td.fontSize
			if isHdr {
				bg = style.th.bgColor
				fg = style.th.color
				sz = style.th.fontSize
			} else if rowIdx%2 == 1 && style.tableEven.bgColor.set {
				bg = style.tableEven.bgColor
			}
			for c := 0; c < numCols; c++ {
				cx := w.style.marginLeft + float64(c)*colW
				w.drawRect(cx, topY-rowH, colW, rowH, bg, tSt.borderColor, 0.5)
				st := style.body
				st.fontSize = sz
				st.lineHeight = tSt.lineHeight
				st.color = fg
				st.align = aligns[c]
				w.curY = topY - pad
				w.drawWrappedLines(wrappedCells[c], cx+pad, cellInnerW, st, isHdr, false)
			}
			w.curY = topY - rowH
		}

		w.curY -= tSt.marginTop
		drawRow(headers, true, 0)
		for idx, r := range rows {
			drawRow(r, false, idx)
		}
		w.curY -= tSt.marginBottom
	}

	inFence := false
	var fenceBuf []string
	inMath := false
	mathEnd := ""
	var mathBuf []string

	for i := 0; i < len(lines); i++ {
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "```") {
			if !inFence {
				inFence = true
				fenceBuf = nil
			} else {
				inFence = false
				renderCodeBlock(fenceBuf)
				fenceBuf = nil
			}
			continue
		}
		if inFence {
			fenceBuf = append(fenceBuf, line)
			continue
		}

		if inMath {
			if trimmed == mathEnd || strings.HasSuffix(trimmed, mathEnd) {
				if tail := strings.TrimSpace(strings.TrimSuffix(trimmed, mathEnd)); tail != "" {
					mathBuf = append(mathBuf, tail)
				}
				inMath = false
				w.renderDisplayMath(strings.Join(mathBuf, " "), cw)
				mathBuf = nil
				continue
			}
			mathBuf = append(mathBuf, trimmed)
			continue
		}

		if strings.HasPrefix(trimmed, `\[`) && strings.HasSuffix(trimmed, `\]`) && len(trimmed) > 4 {
			w.renderDisplayMath(strings.TrimSuffix(strings.TrimPrefix(trimmed, `\[`), `\]`), cw)
			continue
		}
		if strings.HasPrefix(trimmed, "$$") && strings.HasSuffix(trimmed, "$$") && len(trimmed) > 4 {
			w.renderDisplayMath(strings.TrimSuffix(strings.TrimPrefix(trimmed, "$$"), "$$"), cw)
			continue
		}
		if strings.HasPrefix(trimmed, "$$") || strings.HasPrefix(trimmed, `\[`) {
			endTok := "$$"
			first := strings.TrimPrefix(trimmed, "$$")
			if strings.HasPrefix(trimmed, `\[`) {
				endTok = `\]`
				first = strings.TrimPrefix(trimmed, `\[`)
			}
			inMath = true
			mathEnd = endTok
			mathBuf = nil
			if fTrim := strings.TrimSpace(first); fTrim != "" {
				mathBuf = append(mathBuf, fTrim)
			}
			continue
		}

		if mdPageBreakLine.MatchString(trimmed) {
			w.startNewPage()
			continue
		}

		if m := mdImageRe.FindStringSubmatch(trimmed); len(m) == 3 {
			renderImageLine(m[2], m[1])
			continue
		}
		if m := htmlImgRe.FindStringSubmatch(trimmed); len(m) == 2 {
			renderImageLine(m[1], "")
			continue
		}

		if i+1 < len(lines) && isMDTableRow(line) && mdTableSepLine.MatchString(strings.TrimSpace(lines[i+1])) {
			var tbl []string
			for i < len(lines) && isMDTableRow(lines[i]) {
				tbl = append(tbl, lines[i])
				i++
			}
			i--
			renderTable(tbl)
			continue
		}

		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			w.curY -= style.hr.marginTop
			w.ensureSpace(4)
			w.drawLine(w.style.marginLeft, w.curY, w.style.marginLeft+cw, w.curY, style.hr.borderColor, 0.8)
			w.curY -= style.hr.marginBottom
			continue
		}

		if strings.HasPrefix(trimmed, "#") {
			lvl := 0
			for lvl < len(trimmed) && trimmed[lvl] == '#' {
				lvl++
			}
			if lvl >= 1 && lvl <= 6 && (lvl == len(trimmed) || trimmed[lvl] == ' ') {
				hText := strings.TrimSpace(trimmed[lvl:])
				st := style.headings[lvl]
				w.curY -= st.marginTop
				wrapped := w.wrapSpans(tokenizeInline(hText), st, true, false, st.fontSize*0.9, cw)
				w.ensureSpace(float64(len(wrapped))*effLineHeight(st) + 12)
				w.drawWrappedLines(wrapped, w.style.marginLeft, cw, st, true, false)
				if st.hasBorderBot {
					w.curY -= 2
					w.drawLine(w.style.marginLeft, w.curY, w.style.marginLeft+cw, w.curY, st.borderColor, 0.75)
					w.curY -= 4
				}
				w.curY -= st.marginBottom
				continue
			}
		}

		if strings.HasPrefix(trimmed, ">") && (len(trimmed) == 1 || trimmed[1] == ' ') {
			var qLines []string
			for i < len(lines) {
				qt := strings.TrimSpace(lines[i])
				if strings.HasPrefix(qt, ">") && (len(qt) == 1 || qt[1] == ' ') {
					qLines = append(qLines, strings.TrimSpace(strings.TrimPrefix(qt, ">")))
					i++
				} else {
					break
				}
			}
			i--
			st := style.blockquote
			pad := st.padding
			if pad <= 0 {
				pad = 8
			}
			qText := strings.Join(qLines, " ")
			innerW := math.Max(40, cw-pad*2-4)
			wrapped := w.wrapSpans(tokenizeInline(qText), st, false, true, style.codeInline.fontSize, innerW)
			boxH := float64(len(wrapped))*effLineHeight(st) + pad*2
			w.curY -= st.marginTop
			w.ensureSpace(boxH)
			boxY := w.curY - boxH
			w.drawRect(w.style.marginLeft, boxY, cw, boxH, st.bgColor, pdfColor{}, 0)
			w.drawRect(w.style.marginLeft, boxY, 3, boxH, st.borderColor, pdfColor{}, 0)
			w.curY -= pad
			w.drawWrappedLines(wrapped, w.style.marginLeft+pad+4, innerW, st, false, true)
			w.curY -= pad + st.marginBottom
			continue
		}

		if m := mdUnordListRe.FindStringSubmatch(line); len(m) == 3 {
			indentLvl := len(m[1]) / 2
			if indentLvl > 4 {
				indentLvl = 4
			}
			itemTxt := strings.TrimSpace(m[2])
			bullet := "\x95"
			if strings.HasPrefix(itemTxt, "[x] ") || strings.HasPrefix(itemTxt, "[X] ") {
				bullet = "[x]"
				itemTxt = strings.TrimSpace(itemTxt[4:])
			} else if strings.HasPrefix(itemTxt, "[ ] ") {
				bullet = "[ ]"
				itemTxt = strings.TrimSpace(itemTxt[4:])
			}
			xOff := w.style.marginLeft + 10 + float64(indentLvl)*14
			bW := 14.0
			if bullet != "\x95" {
				bW = 20.0
			}
			wrapped := w.wrapSpans(tokenizeInline(itemTxt), style.body, false, false, style.codeInline.fontSize, math.Max(40, cw-(xOff-w.style.marginLeft)-bW))
			w.ensureSpace(effLineHeight(style.body))
			baseY := w.curY - style.body.fontSize*0.85
			fRef, _ := w.resolveFont(style.body, false, false)
			w.pageStream.WriteString(fmt.Sprintf("BT /%s %.2f Tf %.3f %.3f %.3f rg %.2f %.2f Td (%s) Tj ET\n",
				fRef, style.body.fontSize, style.body.color.r, style.body.color.g, style.body.color.b, xOff, baseY, bullet))
			w.drawWrappedLines(wrapped, xOff+bW, math.Max(40, cw-(xOff-w.style.marginLeft)-bW), style.body, false, false)
			w.curY -= style.li.marginBottom
			continue
		}

		if m := mdOrdListRe.FindStringSubmatch(line); len(m) == 4 {
			indentLvl := len(m[1]) / 2
			if indentLvl > 4 {
				indentLvl = 4
			}
			numLabel := m[2] + "."
			xOff := w.style.marginLeft + 10 + float64(indentLvl)*14
			fRef, fTTF := w.resolveFont(style.body, true, false)
			bW := math.Max(18, measureTextWidth(numLabel+" ", style.body.fontFamily, true, false, fTTF, style.body.fontSize))
			wrapped := w.wrapSpans(tokenizeInline(strings.TrimSpace(m[3])), style.body, false, false, style.codeInline.fontSize, math.Max(40, cw-(xOff-w.style.marginLeft)-bW))
			w.ensureSpace(effLineHeight(style.body))
			baseY := w.curY - style.body.fontSize*0.85
			w.pageStream.WriteString(fmt.Sprintf("BT /%s %.2f Tf %.3f %.3f %.3f rg %.2f %.2f Td %s Tj ET\n",
				fRef, style.body.fontSize, style.body.color.r, style.body.color.g, style.body.color.b, xOff, baseY, pdfEscapeWinAnsi(toWinAnsiBytes(numLabel))))
			w.drawWrappedLines(wrapped, xOff+bW, math.Max(40, cw-(xOff-w.style.marginLeft)-bW), style.body, false, false)
			w.curY -= style.li.marginBottom
			continue
		}

		if trimmed == "" {
			w.curY -= style.body.marginBottom * 0.65
			continue
		}

		var paraParts []string
		for i < len(lines) {
			pl := lines[i]
			pt := strings.TrimSpace(pl)
			if pt == "" || strings.HasPrefix(pt, "#") || strings.HasPrefix(pt, "```") ||
				strings.HasPrefix(pt, ">") || pt == "---" || pt == "***" || pt == "___" ||
				mdImageRe.MatchString(pt) || htmlImgRe.MatchString(pt) ||
				mdOrdListRe.MatchString(pl) || mdUnordListRe.MatchString(pl) ||
				mdPageBreakLine.MatchString(pt) || strings.HasPrefix(pt, "$$") || strings.HasPrefix(pt, `\[`) ||
				(i+1 < len(lines) && isMDTableRow(pl) && mdTableSepLine.MatchString(strings.TrimSpace(lines[i+1]))) {
				break
			}
			paraParts = append(paraParts, pt)
			i++
		}
		i--
		paraText := strings.Join(paraParts, " ")
		wrapped := w.wrapSpans(tokenizeInline(paraText), style.body, false, false, style.codeInline.fontSize, cw)
		w.drawWrappedLines(wrapped, w.style.marginLeft, cw, style.body, false, false)
		w.curY -= style.body.marginBottom
	}

	if inFence && len(fenceBuf) > 0 {
		renderCodeBlock(fenceBuf)
	}
	if inMath && len(mathBuf) > 0 {
		w.renderDisplayMath(strings.Join(mathBuf, " "), cw)
	}

	if err := w.finish(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPDF, safeOut); err != nil {
		return "", err
	}
	cleanupTmp = false

	var sizeBytes int64
	if st, err := os.Stat(safeOut); err == nil {
		sizeBytes = st.Size()
	}
	msg := fmt.Sprintf("Successfully rendered PDF to %s (%d page(s), %.1f KB, %d image(s), style: %s",
		filepath.ToSlash(dispOut), w.pageCount, float64(sizeBytes)/1024.0, imgCount, styleName)
	if len(fonts.embedList) > 0 {
		msg += fmt.Sprintf(", %d custom font(s)", len(fonts.embedList))
	}
	msg += ")"
	if len(imgWarnings) > 0 {
		msg += "\nImage warnings: " + strings.Join(imgWarnings, "; ")
	}
	if w.missingUnicode {
		msg += "\nFont warning: Some characters had no available fallback font. Add a font with those glyphs to the workspace's fonts folder."
	}
	debuglog.Log("mkpdf.done out=%s pages=%d bytes=%d imgs=%d fonts=%d", dispOut, w.pageCount, sizeBytes, imgCount, len(fonts.embedList))
	return msg, nil
}
