package tools

import (
	"fmt"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/go-opentype/opentype"
	"github.com/go-opentype/shape"
	"github.com/go-typeset/bidi"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

type pdfUnicodeFace struct {
	*opentype.Font
	face      *opentype.Face
	raw       []byte
	pages     []*pdfGlyphPage
	codes     map[pdfGlyphKey]pdfGlyphCode
	cff       *sfnt.Font
	cffBuffer sfnt.Buffer
}

type pdfGlyphKey struct {
	gid  opentype.GlyphIndex
	text string
}

type pdfGlyphCode struct {
	page *pdfGlyphPage
	code int
}

type pdfGlyphPage struct {
	alias  string
	face   *pdfUnicodeFace
	glyphs []pdfGlyphKey
}

type pdfShapedRun struct {
	face   *pdfUnicodeFace
	glyphs []shape.Glyph
	width  int
}

func (f *pdfUnicodeFace) shape(text string) *pdfShapedRun {
	run := &pdfShapedRun{face: f, glyphs: shape.Shape(f.face, text, shape.Options{Direction: bidi.Auto})}
	for _, g := range run.glyphs {
		run.width += g.XAdvance
	}
	return run
}

func newPDFUnicodeFace(raw []byte) *pdfUnicodeFace {
	font, err := opentype.Parse(raw)
	if err != nil {
		return nil
	}
	return &pdfUnicodeFace{Font: font, face: font.NewFace(font.UnitsPerEm()), raw: raw, codes: make(map[pdfGlyphKey]pdfGlyphCode)}
}

func isPDFTextControl(r rune) bool {
	return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r)
}

func (f *pdfUnicodeFace) covers(r rune) bool {
	if isPDFTextControl(r) {
		return true
	}
	gid, _ := f.GlyphIndex(r)
	return gid != 0
}

func (f *pdfUnicodeFace) coversText(text string) bool {
	for _, r := range text {
		if !f.covers(r) {
			return false
		}
	}
	return true
}

func needsPDFUnicode(r rune) bool {
	_, inWinAnsi := winAnsiExtra[r]
	return !inWinAnsi && (r < 32 || r >= 127 && (r < 160 || r > 255)) && !unicode.IsSpace(r)
}

// Keep the existing WinAnsi layout for ordinary text. On a Unicode word,
// prefer the requested font if it covers the word. Otherwise keep each run
// together for as long as its fallback font has coverage, including marks.
func (w *streamingPDFWriter) splitPDFText(text string, preferred *parsedTTF, family string) []wordChunk {
	if w.fonts == nil {
		return []wordChunk{{text: text}}
	}
	unicodeText := strings.IndexFunc(text, needsPDFUnicode) >= 0
	if !unicodeText && preferred == nil {
		return []wordChunk{{text: text}}
	}
	catalog := w.fonts.unicodeFonts()
	var selected *pdfUnicodeFace
	if preferred != nil {
		selected = catalog.customFace(preferred)
		if selected != nil && selected.coversText(text) {
			if !unicodeText {
				return []wordChunk{{text: text}}
			}
			return []wordChunk{{text: text, shaped: selected.shape(text)}}
		}
	}
	var chunks []wordChunk
	var face *pdfUnicodeFace
	builtin := false
	start := 0
	clusters := graphemes.FromString(text)
	for clusters.Next() {
		i, cluster := clusters.Start(), clusters.Value()
		var next *pdfUnicodeFace
		useBuiltin := selected != nil && !selected.coversText(cluster)
		switch {
		case strings.IndexFunc(cluster, needsPDFUnicode) < 0:
			if face != nil && face.coversText(cluster) {
				next = face
			}
		case selected != nil && selected.coversText(cluster):
			next = selected
		case face != nil && face.coversText(cluster):
			next = face
		default:
			next = catalog.fontForCluster(cluster, family)
			if next == nil {
				w.missingUnicode = true
			}
		}
		if next == face && useBuiltin == builtin {
			continue
		}
		if i > start {
			chunks = append(chunks, shapedPDFChunk(text[start:i], face, builtin))
		}
		start, face, builtin = i, next, useBuiltin
	}
	return append(chunks, shapedPDFChunk(text[start:], face, builtin))
}

func (w *streamingPDFWriter) drawWinAnsiText(ref, text string, x, y, size float64, col pdfColor) {
	missing := strings.IndexFunc(text, needsPDFUnicode) >= 0
	if missing {
		fmt.Fprintf(&w.pageStream, "/Span << /ActualText <FEFF%s> >> BDC\n", pdfUTF16Hex(text))
	}
	fmt.Fprintf(&w.pageStream, "BT /%s %.2f Tf %.3f %.3f %.3f rg %.2f %.2f Td %s Tj ET\n",
		ref, size, col.r, col.g, col.b, x, y, pdfEscapeWinAnsi(toWinAnsiBytes(text)))
	if missing {
		w.pageStream.WriteString("EMC\n")
	}
}

func shapedPDFChunk(text string, face *pdfUnicodeFace, builtin bool) wordChunk {
	chunk := wordChunk{text: text, useBuiltin: builtin}
	if face != nil {
		chunk.shaped = face.shape(text)
	}
	return chunk
}

func splitWideShapedChunk(chunk wordChunk, size, maxWidth float64) []wordChunk {
	face := chunk.shaped.face
	scale := size / float64(face.UnitsPerEm())
	padding := 0.0
	if chunk.code {
		padding = 3
	}
	var pieces []wordChunk
	add := func(text string) {
		part := chunk
		part.text = text
		part.shaped = face.shape(text)
		part.width = float64(part.shaped.width)*scale + padding
		pieces = append(pieces, part)
	}
	// Estimate breaks from the original glyph advances without reshaping
	// every prefix. Reshape each resulting line fragment only once.
	runes := []rune(chunk.text)
	advances := make([]int, len(runes))
	for _, g := range chunk.shaped.glyphs {
		if g.Cluster >= 0 && g.Cluster < len(advances) {
			advances[g.Cluster] += g.XAdvance
		}
	}
	clusters := graphemes.FromString(chunk.text)
	start, pos, width := 0, 0, 0
	for clusters.Next() {
		advance := 0
		for range clusters.Value() {
			advance += advances[pos]
			pos++
		}
		if clusters.Start() > start && float64(width+advance)*scale+padding > maxWidth {
			add(chunk.text[start:clusters.Start()])
			start, width = clusters.Start(), 0
		}
		width += advance
	}
	add(chunk.text[start:])
	return pieces
}

func pdfBidiChunkPositions(line []wordChunk, x float64) []float64 {
	rtl := false
	for _, ch := range line {
		for _, r := range ch.text {
			if class := bidi.ClassOf(r); class == bidi.R || class == bidi.AL {
				rtl = true
				break
			}
		}
		if rtl {
			break
		}
	}
	if !rtl {
		return nil
	}
	var runes []rune
	starts := make([]int, len(line))
	for i, ch := range line {
		starts[i] = len(runes)
		text := ch.text
		if ch.math != nil || text == "" {
			text = "\uFFFC"
		}
		runes = append(runes, []rune(text)...)
	}
	levels := bidi.ResolveLevels(runes, bidi.Auto)
	chunkLevels := make([]bidi.Level, len(line))
	for i, start := range starts {
		chunkLevels[i] = levels[start]
	}
	positions := make([]float64, len(line))
	for _, i := range bidi.Reorder(nil, chunkLevels) {
		positions[i] = x
		x += line[i].width
	}
	return positions
}

func pdfUTF16Hex(text string) string {
	var hex strings.Builder
	for _, unit := range utf16.Encode([]rune(text)) {
		fmt.Fprintf(&hex, "%04X", unit)
	}
	return hex.String()
}

func (w *streamingPDFWriter) drawShapedText(run *pdfShapedRun, text string, x, y, size float64, col pdfColor) {
	// ActualText preserves the logical word even when shaping has reordered
	// marks or replaced several Unicode characters with one glyph.
	fmt.Fprintf(&w.pageStream, "/Span << /ActualText <FEFF%s> >> BDC\n", pdfUTF16Hex(text))
	runes := []rune(text)
	ends := make([]int, len(runes))
	for _, g := range run.glyphs {
		if g.Cluster >= 0 && g.Cluster < len(ends) {
			ends[g.Cluster] = -1
		}
	}
	end := len(runes)
	for i := len(ends) - 1; i >= 0; i-- {
		if ends[i] == -1 {
			ends[i], end = end, i
		}
	}
	scale := size / float64(run.face.UnitsPerEm())
	penX, penY := 0, 0
	currentFont := ""
	fmt.Fprintf(&w.pageStream, "BT %.3f %.3f %.3f rg\n", col.r, col.g, col.b)
	for _, g := range run.glyphs {
		if !g.Invisible {
			cluster := ""
			if g.Cluster >= 0 && g.Cluster < len(ends) && ends[g.Cluster] > g.Cluster {
				cluster = string(runes[g.Cluster:ends[g.Cluster]])
				ends[g.Cluster] = 0
			}
			ref := w.registerUnicodeGlyph(run.face, pdfGlyphKey{gid: g.GID, text: cluster})
			if ref.page.alias != currentFont {
				currentFont = ref.page.alias
				fmt.Fprintf(&w.pageStream, "/%s %.2f Tf\n", currentFont, size)
			}
			glyphScale := g.Scale
			if glyphScale == 0 {
				glyphScale = 1
			}
			fmt.Fprintf(&w.pageStream, "%.5f 0 0 %.5f %.3f %.3f Tm <%02X> Tj\n", glyphScale, glyphScale,
				x+float64(penX+g.XOffset)*scale, y+float64(penY+g.YOffset)*scale, ref.code)
		}
		penX += g.XAdvance
		penY += g.YAdvance
	}
	w.pageStream.WriteString("ET\nEMC\n")
}

func (w *streamingPDFWriter) registerUnicodeGlyph(face *pdfUnicodeFace, key pdfGlyphKey) pdfGlyphCode {
	if code, ok := face.codes[key]; ok {
		return code
	}
	var page *pdfGlyphPage
	if n := len(face.pages); n > 0 {
		page = face.pages[n-1]
	}
	if page == nil || len(page.glyphs) == 255 {
		page = &pdfGlyphPage{alias: fmt.Sprintf("UF%d", len(w.unicodePages)+1), face: face}
		face.pages = append(face.pages, page)
		w.unicodePages = append(w.unicodePages, page)
	}
	page.glyphs = append(page.glyphs, key)
	ref := pdfGlyphCode{page: page, code: len(page.glyphs)}
	face.codes[key] = ref
	return ref
}

func (w *streamingPDFWriter) writeUnicodeFonts(ids map[string]int) error {
	for _, page := range w.unicodePages {
		fontID, err := w.writeUnicodeFont(page)
		if err != nil {
			return err
		}
		ids[page.alias] = fontID
		if w.lowMem {
			runtime.GC()
			runtime.Gosched()
		}
	}
	return nil
}

// Type3 embeds only the glyph outlines the document actually uses. It works
// with the same shaped glyphs for TrueType and CFF fonts, without retaining
// a full font program for each script in the output PDF.
func (w *streamingPDFWriter) writeUnicodeFont(page *pdfGlyphPage) (int, error) {
	var procs, widths, names strings.Builder
	for i, glyph := range page.glyphs {
		code := i + 1
		advance := page.face.face.AdvanceIndex(glyph.gid)
		var commands strings.Builder
		fmt.Fprintf(&commands, "%d 0 d0\n", advance)
		outline, _ := page.face.outline(glyph.gid)
		writePDFGlyphOutline(&commands, outline)
		id, err := w.writeUnicodeStream(commands.String())
		if err != nil {
			return 0, err
		}
		fmt.Fprintf(&procs, "/g%d %d 0 R ", code, id)
		fmt.Fprintf(&widths, "%d ", advance)
		fmt.Fprintf(&names, "/g%d ", code)
		if w.lowMem && code%16 == 0 {
			runtime.Gosched()
		}
	}
	var cmap strings.Builder
	cmap.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n/CMapName /FEDLiteUnicode def\n/CMapType 2 def\n1 begincodespacerange\n<00> <FF>\nendcodespacerange\n")
	for start := 0; start < len(page.glyphs); start += 100 {
		end := min(start+100, len(page.glyphs))
		count := 0
		var entries strings.Builder
		for i := start; i < end; i++ {
			if text := page.glyphs[i].text; text != "" {
				fmt.Fprintf(&entries, "<%02X> <%s>\n", i+1, pdfUTF16Hex(text))
				count++
			}
		}
		if count > 0 {
			fmt.Fprintf(&cmap, "%d beginbfchar\n%sendbfchar\n", count, entries.String())
		}
	}
	cmap.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend")
	toUnicodeID, err := w.writeUnicodeStream(cmap.String())
	if err != nil {
		return 0, err
	}
	x1, y1, x2, y2 := page.face.FontBBox()
	scale := 1 / float64(page.face.UnitsPerEm())
	id := w.nextObjID
	w.nextObjID++
	body := fmt.Sprintf("<< /Type /Font /Subtype /Type3 /Name /%s /FontBBox [%d %d %d %d] /FontMatrix [%.9f 0 0 %.9f 0 0] /CharProcs << %s>> /Encoding << /Type /Encoding /Differences [1 %s] >> /FirstChar 1 /LastChar %d /Widths [%s] /Resources << >> /ToUnicode %d 0 R >>",
		page.alias, x1, y1, x2, y2, scale, scale, procs.String(), names.String(), len(page.glyphs), widths.String(), toUnicodeID)
	return id, w.writeObject(id, []byte(body))
}

func (w *streamingPDFWriter) writeUnicodeStream(content string) (int, error) {
	id := w.nextObjID
	w.nextObjID++
	body := fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content)
	return id, w.writeObject(id, []byte(body))
}

// Use the shaping face's outlines first. The sfnt decoder also handles
// CID-keyed CFF charstrings rejected by that face.
func (face *pdfUnicodeFace) outline(gid opentype.GlyphIndex) ([]opentype.Segment, bool) {
	if outline, ok := face.face.GlyphOutline(gid); ok {
		return outline, true
	}
	if !face.IsCIDKeyed() {
		return nil, false
	}
	if face.cff == nil {
		face.cff, _ = sfnt.Parse(face.raw)
	}
	if face.cff == nil {
		return nil, false
	}
	segments, err := face.cff.LoadGlyph(&face.cffBuffer, sfnt.GlyphIndex(gid), fixed.I(face.UnitsPerEm()), nil)
	if err != nil {
		return nil, false
	}
	point := func(p fixed.Point26_6) opentype.Point {
		return opentype.Point{X: float64(p.X) / 64, Y: -float64(p.Y) / 64}
	}
	outline := make([]opentype.Segment, 0, len(segments))
	add := func(op opentype.SegmentOp, p, q opentype.Point) {
		outline = append(outline, opentype.Segment{Op: op, P: [2]opentype.Point{p, q}})
	}
	var pen, zero opentype.Point
	for _, seg := range segments {
		p := point(seg.Args[0])
		switch seg.Op {
		case sfnt.SegmentOpMoveTo:
			if len(outline) > 0 {
				add(opentype.SegClose, zero, zero)
			}
			add(opentype.SegMoveTo, p, zero)
			pen = p
		case sfnt.SegmentOpLineTo:
			add(opentype.SegLineTo, p, zero)
			pen = p
		case sfnt.SegmentOpQuadTo:
			pen = point(seg.Args[1])
			add(opentype.SegQuadTo, p, pen)
		case sfnt.SegmentOpCubeTo:
			q, end := point(seg.Args[1]), point(seg.Args[2])
			// Flatten cubic segments so a TrueType substitute can use them.
			for i := 1; i <= 8; i++ {
				t := float64(i) / 8
				u := 1 - t
				x := u*u*u*pen.X + 3*u*u*t*p.X + 3*u*t*t*q.X + t*t*t*end.X
				y := u*u*u*pen.Y + 3*u*u*t*p.Y + 3*u*t*t*q.Y + t*t*t*end.Y
				add(opentype.SegLineTo, opentype.Point{X: x, Y: y}, zero)
			}
			pen = end
		}
	}
	if len(outline) > 0 {
		add(opentype.SegClose, zero, zero)
	}
	return outline, true
}

func writePDFGlyphOutline(dst *strings.Builder, outline []opentype.Segment) {
	var cur opentype.Point
	for _, seg := range outline {
		p := seg.P[0]
		switch seg.Op {
		case opentype.SegMoveTo:
			fmt.Fprintf(dst, "%.2f %.2f m\n", p.X, p.Y)
			cur = p
		case opentype.SegLineTo:
			fmt.Fprintf(dst, "%.2f %.2f l\n", p.X, p.Y)
			cur = p
		case opentype.SegQuadTo:
			end := seg.P[1]
			fmt.Fprintf(dst, "%.2f %.2f %.2f %.2f %.2f %.2f c\n",
				(cur.X+2*p.X)/3, (cur.Y+2*p.Y)/3, (end.X+2*p.X)/3, (end.Y+2*p.Y)/3, end.X, end.Y)
			cur = end
		case opentype.SegClose:
			dst.WriteString("h\n")
		}
	}
	if len(outline) > 0 {
		dst.WriteString("f\n")
	}
}
