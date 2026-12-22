package tools

import (
	"encoding/binary"
	"math"
	"runtime"

	"github.com/go-opentype/opentype"
)

type pdfSubstituteGlyph struct {
	face *pdfUnicodeFace
	gid  opentype.GlyphIndex
}

// A downloaded family can be split into several files. Combine only the
// necessary outlines into an in-memory TrueType font so one PDF CID font
// can address the glyphs from all those files through its CIDToGIDMap.
func pdfSubstituteFont(glyphs map[int]pdfSubstituteGlyph, codes []int, lowMem bool) ([]byte, map[pdfSubstituteGlyph]uint16) {
	be := binary.BigEndian
	const outlineBudget = 4 << 20
	head := make([]byte, 54)
	be.PutUint32(head, 0x00010000)
	be.PutUint32(head[12:], 0x5f0f3cf5)
	be.PutUint16(head[18:], 1000)
	be.PutUint16(head[50:], 1)
	hhea, maxp := make([]byte, 36), make([]byte, 32)
	be.PutUint32(hhea, 0x00010000)
	be.PutUint16(hhea[4:], 1000)
	be.PutUint32(maxp, 0x00010000)
	be.PutUint16(maxp[14:], 1)

	// GID zero is an empty .notdef glyph.
	var glyf []byte
	loca, hmtx := make([]byte, 4), make([]byte, 4)
	remap := make(map[pdfSubstituteGlyph]uint16)
	next := uint16(1)
	for i, cid := range codes {
		if lowMem && i%32 == 0 {
			runtime.Gosched()
		}
		ref, ok := glyphs[cid]
		if !ok || remap[ref] != 0 {
			continue
		}
		outline, ok := ref.face.outline(ref.gid)
		if !ok {
			continue
		}
		glyph := pdfGlyfOutline(outline, 1000/float64(ref.face.UnitsPerEm()))
		if len(glyf)+len(glyph) > outlineBudget {
			break
		}
		remap[ref] = next
		next++
		loca = be.AppendUint32(loca, uint32(len(glyf)))
		glyf = append(glyf, glyph...)
		width := 1000 * ref.face.face.AdvanceIndex(ref.gid) / ref.face.UnitsPerEm()
		hmtx = be.AppendUint16(hmtx, uint16(width))
		var bearing uint16
		if len(glyph) > 0 {
			bearing = be.Uint16(glyph[2:4])
		}
		hmtx = be.AppendUint16(hmtx, bearing)
	}
	loca = be.AppendUint32(loca, uint32(len(glyf)))
	be.PutUint16(hhea[34:], next)
	be.PutUint16(maxp[4:], next)
	tables := []struct {
		name string
		data []byte
	}{{"glyf", glyf}, {"head", head}, {"hhea", hhea}, {"hmtx", hmtx}, {"loca", loca}, {"maxp", maxp}}
	font := make([]byte, 12+len(tables)*16)
	be.PutUint32(font, 0x00010000)
	be.PutUint16(font[4:], uint16(len(tables)))
	be.PutUint16(font[6:], 64)
	be.PutUint16(font[8:], 2)
	be.PutUint16(font[10:], 32)
	headOffset := 0
	for i, table := range tables {
		offset := len(font)
		font = append(font, table.data...)
		for len(font)%4 != 0 {
			font = append(font, 0)
		}
		record := font[12+16*i:]
		copy(record[:4], table.name)
		be.PutUint32(record[4:], pdfSFNTChecksum(font[offset:]))
		be.PutUint32(record[8:], uint32(offset))
		be.PutUint32(record[12:], uint32(len(table.data)))
		if table.name == "head" {
			headOffset = offset
		}
	}
	be.PutUint32(font[headOffset+8:], 0xb1b0afba-pdfSFNTChecksum(font))
	return font, remap
}

func pdfSFNTChecksum(data []byte) uint32 {
	var sum uint32
	for i := 0; i < len(data); i += 4 {
		sum += binary.BigEndian.Uint32(data[i:])
	}
	return sum
}

func pdfGlyfOutline(outline []opentype.Segment, scale float64) []byte {
	be := binary.BigEndian
	var ends, xs, ys, flags []byte
	x, y := 0, 0
	xMin, yMin, xMax, yMax := 32767, 32767, -32768, -32768
	add := func(point opentype.Point, onCurve byte) {
		nextX, nextY := int(math.Round(point.X*scale)), int(math.Round(point.Y*scale))
		xs = be.AppendUint16(xs, uint16(nextX-x))
		ys = be.AppendUint16(ys, uint16(nextY-y))
		x, y = nextX, nextY
		xMin, yMin, xMax, yMax = min(xMin, x), min(yMin, y), max(xMax, x), max(yMax, y)
		flags = append(flags, onCurve)
	}
	for _, segment := range outline {
		switch segment.Op {
		case opentype.SegMoveTo, opentype.SegLineTo:
			add(segment.P[0], 1)
		case opentype.SegQuadTo:
			add(segment.P[0], 0)
			add(segment.P[1], 1)
		case opentype.SegClose:
			ends = be.AppendUint16(ends, uint16(len(flags)-1))
		}
	}
	if len(ends) == 0 || len(ends)/2 > 32767 || len(flags) > 65535 {
		return nil
	}
	data := be.AppendUint16(nil, uint16(len(ends)/2))
	for _, bound := range []int{xMin, yMin, xMax, yMax} {
		data = be.AppendUint16(data, uint16(bound))
	}
	data = append(data, ends...)
	data = be.AppendUint16(data, 0) // No TrueType instructions.
	data = append(data, flags...)
	data = append(data, xs...)
	return append(data, ys...)
}
