package tools

import (
	"bytes"
	"encoding/binary"
	"github.com/go-opentype/fonts/dejavusans"
	"strings"
	"testing"
)

func TestRegressionWrapUnbrokenLinks(t *testing.T) {
	w := &streamingPDFWriter{style: defaultPDFStyleSheet()}
	for _, code := range []bool{false, true} {
		word := strings.Repeat("appendix42", 9)
		lines := w.wrapSpans([]textSpan{{text: "  "}, {text: word, link: "#notes", strike: true, code: code}, {text: "  "}}, pdfElemStyle{fontSize: 12}, true, true, 10, 47)
		var joined strings.Builder
		for _, line := range lines {
			if len(line) != 1 {
				t.Fatalf("unexpected padding or blank line: %+v", line)
			}
			c := line[0]
			if !c.bold || !c.italic || !c.strike || c.link != "#notes" || c.code != code || c.width > 47 || c.width <= 0 {
				t.Fatalf("bad fragment %+v", c)
			}
			joined.WriteString(c.text)
		}
		if joined.String() != word {
			t.Fatal(joined.String())
		}
	}
}
func TestRegressionFontDirectory(t *testing.T) {
	be := binary.BigEndian
	dir := map[string]int{}
	for i := 12; i < 12+16*int(be.Uint16(dejavusans.TTF[4:])); i += 16 {
		dir[string(dejavusans.TTF[i:i+4])] = i
	}
	for tag, n := range map[string]uint32{"head": 43, "maxp": 5, "hhea": 35, "hmtx": 1, "cmap": 3} {
		data := bytes.Clone(dejavusans.TTF)
		be.PutUint32(data[dir[tag]+12:], n)
		if _, err := parseTTF(data, "fixture"); err == nil {
			t.Errorf("accepted short %s", tag)
		}
	}
	data := bytes.Clone(dejavusans.TTF)
	cmap := data[be.Uint32(data[dir["cmap"]+8:]):]
	original, err := parseTTF(data, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	// Keep only format 12, used by fonts covering supplementary Unicode planes.
	for i := 4; i < 4+8*int(be.Uint16(cmap[2:])); i += 8 {
		sub := cmap[be.Uint32(cmap[i+4:]):]
		if be.Uint16(sub) != 12 {
			be.PutUint16(sub, 0)
		}
	}
	font, err := parseTTF(data, "---")
	if err != nil {
		t.Fatal(err)
	}
	if font.psName != "CustomFont" || font.widths != original.widths {
		t.Fatal("format 12 changed WinAnsi text widths")
	}
	be.PutUint16(cmap[2:], 0)
	if _, err := parseTTF(data, "fixture"); err == nil {
		t.Fatal("accepted empty cmap")
	}
}
