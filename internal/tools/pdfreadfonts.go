package tools

import (
	_ "embed"
	"encoding/binary"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/go-opentype/opentype"
	"github.com/go-pdfkit/pdffont"
	"github.com/go-pdfkit/reader"
)

//go:embed fonts/StandardSymbolsPS.t1
var pdfSymbolType1 []byte

var standardSymbol = sync.OnceValues(func() (*opentype.Font, error) {
	return opentype.ParseType1(pdfSymbolType1)
})

// Prepare simple font encodings before handing the page to the rasterizer.
// TeX math fonts can use the embedded program's encoding without declaring
// an Encoding dictionary. The PDF default Latin encoding then draws the
// wrong glyphs wherever the two encodings disagree.
func preparePDFPageFonts(doc *reader.Document, pageNum int, fonts *pdfFontCatalog) error {
	page, err := doc.Page(pageNum)
	if err != nil {
		return err
	}
	resources, _ := doc.GetDict(page, "Resources")
	visited := make(map[reader.Ref]bool)
	preparePDFResources(doc, resources, visited, 0, fonts)
	return nil
}

func preparePDFResources(doc *reader.Document, resources reader.Dict, visited map[reader.Ref]bool, depth int, catalog *pdfFontCatalog) {
	if resources == nil || depth >= 32 {
		return
	}
	if fonts, ok := doc.GetDict(resources, "Font"); ok {
		for _, entry := range fonts {
			value, err := doc.Resolve(entry)
			if font, ok := reader.ToDict(value); err == nil && ok {
				if subtype, _ := reader.ToName(font.Get("Subtype")); subtype == "Type0" {
					preparePDFCompositeFallback(doc, font, catalog)
				} else {
					preparePDFSimpleFont(doc, font)
				}
			}
		}
	}
	for _, kind := range []reader.Name{"XObject", "Pattern"} {
		group, _ := doc.GetDict(resources, kind)
		for _, entry := range group {
			if ref, ok := entry.(reader.Ref); ok {
				if visited[ref] {
					continue
				}
				visited[ref] = true
			}
			value, err := doc.Resolve(entry)
			if stream, ok := reader.ToStream(value); err == nil && ok {
				nested, _ := doc.GetDict(stream.Dict, "Resources")
				preparePDFResources(doc, nested, visited, depth+1, catalog)
			}
		}
	}
}

// A PDF without a font program can still carry a Unicode map. Use that map to
// match the document's CIDs to the substitute font's glyph IDs. Embedded fonts
// already carry the shaped glyphs and retain their original mapping.
func preparePDFCompositeFallback(doc *reader.Document, font reader.Dict, catalog *pdfFontCatalog) {
	if font["FEDLiteFallbackIncomplete"] != nil {
		catalog.unresolved = true
	}
	encoding, _ := doc.Resolve(font.Get("Encoding"))
	if encoding != reader.Name("Identity-H") {
		return
	}
	descendants, _ := doc.Resolve(font.Get("DescendantFonts"))
	children, _ := reader.ToArray(descendants)
	if len(children) == 0 {
		return
	}
	child, _ := doc.Resolve(children[0])
	cidFont, ok := reader.ToDict(child)
	if !ok {
		return
	}
	desc, _ := doc.GetDict(cidFont, "FontDescriptor")
	if desc["FontFile"] != nil || desc["FontFile2"] != nil || desc["FontFile3"] != nil {
		return
	}
	value, _ := doc.Resolve(font.Get("ToUnicode"))
	stream, ok := reader.ToStream(value)
	if !ok {
		return
	}
	decoded := doc.DecodeStreamRecoveringLimit(stream, 256<<10)
	if decoded.Recovered || decoded.Image != "" {
		return
	}
	mapping := pdffont.ReadToUnicode(decoded.Data)
	var codes []int
	var hasUnicode bool
	for cid, text := range mapping {
		if cid >= 0 && cid <= 65535 && text != "" {
			codes = append(codes, cid)
			hasUnicode = hasUnicode || strings.IndexFunc(text, needsPDFUnicode) >= 0
		}
	}
	if !hasUnicode {
		return
	}
	sort.Ints(codes)
	codes = codes[:min(len(codes), 4096)]
	glyphs := make(map[int]pdfSubstituteGlyph)
	var firstFace *pdfUnicodeFace
	var multipleFaces bool
	last := 0
	// Find a regional hint before asking for Han glyphs from a composite font.
	if catalog.noto.cjk == "" {
		for _, cid := range codes {
			if regional := notoCJKHint(mapping[cid]); regional != "" {
				catalog.noto.cjk = regional
				break
			}
		}
	}
	for i, cid := range codes {
		if catalog.lowMem && i%32 == 0 {
			runtime.Gosched()
		}
		text := mapping[cid]
		face := firstFace
		if face == nil || !face.coversText(text) {
			face = catalog.fontForCluster(text, "")
		}
		if face == nil {
			font["FEDLiteFallbackIncomplete"] = reader.Integer(1)
			catalog.unresolved = true
			continue
		}
		gid := pdfFallbackGlyph(face, text)
		if gid == 0 {
			font["FEDLiteFallbackIncomplete"] = reader.Integer(1)
			catalog.unresolved = true
			continue
		}
		if firstFace == nil {
			firstFace = face
		} else if firstFace != face {
			multipleFaces = true
		}
		glyphs[cid] = pdfSubstituteGlyph{face, gid}
		last = cid
	}
	if firstFace == nil {
		return
	}
	program := firstFace.raw
	var remap map[pdfSubstituteGlyph]uint16
	if multipleFaces || firstFace.IsCIDKeyed() {
		program, remap = pdfSubstituteFont(glyphs, codes, catalog.lowMem)
	}
	cidMap := make([]byte, (last+1)*2)
	widths := make(reader.Array, 0, len(glyphs)*2)
	for _, cid := range codes {
		ref, ok := glyphs[cid]
		if !ok {
			continue
		}
		gid := uint16(ref.gid)
		if remap != nil {
			gid = remap[ref]
		}
		binary.BigEndian.PutUint16(cidMap[cid*2:], gid)
		if cidFont["W"] == nil {
			width := 1000 * ref.face.face.AdvanceIndex(ref.gid) / ref.face.UnitsPerEm()
			widths = append(widths, reader.Integer(cid), reader.Array{reader.Integer(width)})
		}
	}
	baseFont, _ := reader.ToName(font.Get("BaseFont"))
	newDesc := reader.Dict{"Type": reader.Name("FontDescriptor"), "FontName": baseFont}
	for key, value := range desc {
		newDesc[key] = value
	}
	if string(program[:4]) == "OTTO" {
		newDesc["FontFile3"] = &reader.Stream{Dict: reader.Dict{"Subtype": reader.Name("OpenType")}, Raw: program}
	} else {
		newDesc["FontFile2"] = &reader.Stream{Dict: reader.Dict{}, Raw: program}
	}
	cidFont["FontDescriptor"] = newDesc
	cidFont["Subtype"] = reader.Name("CIDFontType2")
	cidFont["CIDToGIDMap"] = &reader.Stream{Dict: reader.Dict{}, Raw: cidMap}
	if len(widths) > 0 {
		cidFont["W"] = widths
	}
}

func pdfFallbackGlyph(face *pdfUnicodeFace, text string) opentype.GlyphIndex {
	var first rune
	count := 0
	for _, next := range text {
		if count == 0 {
			first = next
		}
		count++
	}
	if count == 1 {
		gid, _ := face.GlyphIndex(first)
		return gid
	}
	// Some PDFs map one CID to an entire conjunct. A single shaped glyph can
	// stand in for it directly, but a general run can't fit one CID.
	if count > 1 && count <= 16 && face.coversText(text) {
		glyphs := face.shape(text).glyphs
		if len(glyphs) == 1 && !glyphs[0].Invisible {
			return glyphs[0].GID
		}
	}
	return 0
}

func preparePDFSimpleFont(doc *reader.Document, font reader.Dict) {
	subtype, _ := reader.ToName(font.Get("Subtype"))
	if subtype != "Type1" && subtype != "MMType1" {
		return
	}

	baseFont, _ := reader.ToName(font.Get("BaseFont"))
	name := string(baseFont)
	if len(name) > 7 && name[6] == '+' {
		name = name[7:]
	}
	symbol := strings.EqualFold(name, "Symbol") || strings.EqualFold(name, "StandardSymbolsPS")
	desc, _ := doc.GetDict(font, "FontDescriptor")
	encoding, _ := doc.Resolve(font.Get("Encoding"))
	encodingName, _ := reader.ToName(encoding)
	encodingDict, custom := reader.ToDict(encoding)
	hasEmbedded := desc["FontFile"] != nil || desc["FontFile2"] != nil || desc["FontFile3"] != nil

	var program *opentype.Font
	if symbol && !hasEmbedded {
		program, _ = standardSymbol()
		if program == nil {
			return
		}
		newDesc := reader.Dict{"Type": reader.Name("FontDescriptor"), "FontName": baseFont}
		for key, value := range desc {
			newDesc[key] = value
		}
		newDesc["FontFile"] = &reader.Stream{Dict: reader.Dict{}, Raw: pdfSymbolType1}
		font["FontDescriptor"] = newDesc
	} else {
		if encodingName != "" || custom && encodingDict["BaseEncoding"] != nil {
			return
		}
		program = pdfEmbeddedType1(doc, desc)
		if program == nil {
			return
		}
	}

	if encodingName != "" && encodingName != "Symbol" && encodingName != "SymbolEncoding" {
		return
	}
	if custom && encodingDict["BaseEncoding"] != nil {
		return
	}
	var differences reader.Array
	names := make([]reader.Name, 256)
	for code := range names {
		if gid, ok := program.GlyphIndexByCode(byte(code)); ok && gid != 0 {
			if glyph, ok := program.GlyphName(gid); ok {
				names[code] = reader.Name(glyph)
			}
		}
	}
	if custom {
		raw, _ := doc.Resolve(encodingDict.Get("Differences"))
		overrides, _ := reader.ToArray(raw)
		code := 256
		for _, entry := range overrides {
			value, _ := doc.Resolve(entry)
			if n, ok := reader.ToInt(value); ok {
				code = 256
				if n >= 0 && n < 256 {
					code = int(n)
				}
			} else if glyph, ok := reader.ToName(value); ok && code < 256 {
				names[code] = glyph
				code++
			}
		}
	}
	for code, glyph := range names {
		if glyph != "" {
			differences = append(differences, reader.Integer(code), glyph)
		}
	}
	if len(differences) == 0 {
		return
	}
	font["Encoding"] = reader.Dict{"Differences": differences}

	if symbol && font["Widths"] == nil {
		face := program.NewFace(program.UnitsPerEm())
		widths := make(reader.Array, len(names))
		for code, glyph := range names {
			width := 0
			if gid, ok := program.GlyphIndexByName(string(glyph)); ok {
				width = 1000 * face.AdvanceIndex(gid) / program.UnitsPerEm()
			}
			widths[code] = reader.Integer(width)
		}
		font["FirstChar"], font["LastChar"], font["Widths"] = reader.Integer(0), reader.Integer(255), widths
	}
}

func pdfEmbeddedType1(doc *reader.Document, desc reader.Dict) *opentype.Font {
	for _, key := range []reader.Name{"FontFile", "FontFile3"} {
		value, err := doc.Resolve(desc.Get(key))
		stream, ok := reader.ToStream(value)
		if err != nil || !ok {
			continue
		}
		decoded := doc.DecodeStreamRecoveringLimit(stream, 6<<20)
		if decoded.Recovered || decoded.Image != "" || len(decoded.Data) == 0 {
			continue
		}
		if key == "FontFile" {
			font, _ := opentype.ParseType1(decoded.Data)
			return font
		}
		font, _ := opentype.ParseCFF(decoded.Data)
		return font
	}
	return nil
}
