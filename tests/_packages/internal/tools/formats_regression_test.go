package tools

import (
	"context"
	"encoding/binary"
	"errors"
	"github.com/go-opentype/fonts/dejavusans"
	"image"
	"image/color"
	"image/gif"
	"os"
	"strings"
	"testing"
)

func TestRegressionFontCollection(t *testing.T) {
	// TrueType collection offsets are relative to the collection, not the face.
	data := append(make([]byte, 16), dejavusans.TTF...)
	copy(data, "ttcf")
	be := binary.BigEndian
	be.PutUint32(data[4:], 65536)
	be.PutUint32(data[8:], 1)
	be.PutUint32(data[12:], 16)
	count := int(be.Uint16(data[20:]))
	for i := 0; i < count; i++ {
		off := data[16+12+16*i+8:]
		be.PutUint32(off, be.Uint32(off)+16)
	}
	f, err := os.CreateTemp(t.TempDir(), "font*.ttc")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{0, 32, 4096} {
		if readPDFSFNT(f, 0, int64(len(data)), budget) != nil {
			t.Fatal("exceeded budget", budget)
		}
	}
	if readPDFSFNT(f, 0, 100, len(data)) != nil {
		t.Fatal("read beyond declared file size")
	}
	raw := readPDFSFNT(f, 0, int64(len(data)), len(data))
	if _, err := parseTTF(raw, "fixture"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		entry := raw[12+16*i:]
		start := int(be.Uint32(entry[8:]))
		length := int(be.Uint32(entry[12:]))
		if start%4 != 0 || start+length > len(raw) {
			t.Fatal("bad table", i)
		}
	}
	for _, variant := range []string{"regular", "bold", "italic", "bolditalic"} {
		for _, other := range []string{"regular", "bold", "italic", "bolditalic"} {
			if variant != other && scoreTTFVariant("sample"+variant, variant) <= scoreTTFVariant("sample"+other, variant) {
				t.Error(variant, other)
			}
		}
	}
}
func TestRegressionFontSelection(t *testing.T) {
	subset := notoSubset{ranges: parseNotoRanges("u+0042-005A, U+0041, U+00??, U+0100-012F, U+0900-097F, junk, U+FFFF-00FF, U+200000")}
	if len(subset.ranges) != 2 || !subset.covers("Aßनमस्ते") || subset.covers("A界") {
		t.Fatal(subset)
	}
	families := notoCJKLanguageFamilies([]string{"zh_Hant", "Chinese Traditional", "zh-cn", "Simplified Chinese", "ja-JP", "Korean", "en"})
	if strings.Join(families, ",") != "Noto Sans TC,Noto Sans SC,Noto Sans JP,Noto Sans KR" {
		t.Fatal(families)
	}
	for sample, want := range map[string]string{"あ": "Noto Sans JP", "한": "Noto Sans KR", "ㄅ": "Noto Sans TC", "न": "Noto Sans Devanagari", "བ": "Noto Serif Tibetan", "α": "Noto Sans", "漢": "Noto Sans SC"} {
		if got := notoFamily([]rune(sample)[0], ""); got != want {
			t.Error(sample, got)
		}
	}
	for _, text := range []string{"あ", "한", "ㄅ"} {
		if hint := notoCJKHint(text); hint == "" || notoFamily('漢', hint) != hint {
			t.Fatal(text, hint)
		}
	}
}
func TestRegressionGIFDisposal(t *testing.T) {
	palette := color.Palette{color.Black, color.White, color.RGBA{R: 255, A: 255}}
	frames := &gif.GIF{Config: image.Config{Width: 4, Height: 2, ColorModel: palette}, Disposal: []byte{gif.DisposalNone, gif.DisposalPrevious, gif.DisposalBackground, gif.DisposalNone}, Delay: []int{1, 2, 3, 4}}
	for i := 0; i < 4; i++ {
		rect := image.Rect(i, 0, i+1, 1)
		if i == 0 {
			rect = image.Rect(0, 0, 4, 2)
		}
		img := image.NewPaletted(rect, palette)
		for j := range img.Pix {
			img.Pix[j] = 1
			if i > 0 {
				img.Pix[j] = 2
			}
		}
		frames.Image = append(frames.Image, img)
	}
	write := func() *os.File {
		f, err := os.CreateTemp(t.TempDir(), "animation")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		if err = gif.EncodeAll(f, frames); err != nil {
			t.Fatal(err)
		}
		f.Seek(0, 0)
		return f
	}
	for _, low := range []bool{true, false} {
		f := write()
		seq, err := indexGIF(t.Context(), f, 100)
		if err != nil || len(seq.frames) != 4 {
			t.Fatal(err)
		}
		seen := 0
		err = seq.render(t.Context(), f, 3, 4, low, func(i int, img image.Image) error {
			seen++
			if color.RGBAModel.Convert(img.At(1, 0)) != (color.RGBA{255, 255, 255, 255}) {
				t.Fatal("previous frame not restored")
			}
			if i == 4 {
				r, _, _, _ := img.At(2, 0).RGBA()
				if r != 0 {
					t.Fatal("background not restored")
				}
			}
			return nil
		})
		if err != nil || seen != 2 {
			t.Fatal(seen, err)
		}
	}
	if _, err := indexGIF(t.Context(), write(), 3); err == nil {
		t.Fatal("oversized canvas allowed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := indexGIF(ctx, write(), 100); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
