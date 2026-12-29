package tools

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-opentype/fonts/dejavusans"
)

func TestRegressionMathTypesetting(t *testing.T) {
	expressions := []string{
		`\left\langle \Psi | \hbar \right\rangle = \frac{a_1+b^2}{\sqrt[3]{x}}\quad \Alpha \omicron\Delta\cdot\beta\rightarrow\infty`,
		`\int_0^1 \iint_D \iiint_V \oint_C \sum_{i=0}^{n}\prod_j \sin(x)\,dx`,
		`\mathbf{x}\boldsymbol{\theta}\mathit{abc}\mathrm{kg}\operatorname{arg}\mathcal{L}\mathbb{RNCZQ}\text{ if }\textbf{yes}\textit{or}\mbox{no}`,
		`\hat{x}+\bar{y}+\tilde{z}+\vec{AB}+\dot{x}+\ddot{y}+\overline{abc}\;\!\:\qquad\{1,2\}`,
		`\left(\left[ \left|\sqrt{a}+\tfrac{b}{c}\right|\right]\right)\leq\left\{1\right\}`,
	}
	for _, env := range []string{"pmatrix", "bmatrix", "vmatrix", "Bmatrix", "Vmatrix", "cases"} {
		expr := `\begin{` + env + `}1&2\\3&4\end{` + env + `}`
		if box := layoutInlineMath(expr, 12); box.ascent+box.descent <= 20 {
			t.Errorf("%s lost second row: %+v", env, box)
		}
		expressions = append(expressions, expr)
	}
	for _, expr := range expressions {
		b := layoutInlineMath(expr, 12)
		if b.w <= 0 || b.ascent <= 0 || math.IsNaN(b.w) || b.draw == nil {
			t.Errorf("no layout for %s", expr)
			continue
		}
		w := &streamingPDFWriter{style: defaultPDFStyleSheet(), curY: 2000}
		b.draw(w, 5, 100, pdfColor{})
		if w.pageStream.Len() == 0 {
			t.Fatalf("empty formula %s", expr)
		}
		w.pageStream.Reset()
		w.renderDisplayMath(expr, 140)
		data := w.pageStream.String()
		if w.curY >= 2000 || len(data) == 0 || strings.Contains(data, "NaN") || strings.Contains(data, "Inf") || strings.Count(data, "BT ") != strings.Count(data, " ET") {
			t.Errorf("invalid math stream for %s: %.90s", expr, data)
		}
	}
	for _, expr := range []string{`x^2`, `\frac{x}{y}`, `\sqrt{x}`, `\hat{x}`} {
		base, b := layoutInlineMath("x", 12), layoutInlineMath(expr, 12)
		if b.ascent+b.descent <= base.ascent+base.descent {
			t.Errorf("%s would overlap neighboring lines", expr)
		}
	}
}

// Repackage the fixture's original SFNT tables, with both compressed and raw entries.
func fixtureWOFF(t *testing.T) []byte {
	t.Helper()
	be := binary.BigEndian
	src := dejavusans.TTF
	n := int(be.Uint16(src[4:]))
	out := make([]byte, 44+n*20)
	copy(out, "wOFF")
	copy(out[4:], src[:4])
	be.PutUint16(out[12:], uint16(n))
	be.PutUint32(out[16:], uint32(len(src)))
	for i := 0; i < n; i++ {
		table := src[12+i*16:]
		offset, size := be.Uint32(table[8:]), be.Uint32(table[12:])
		data := src[offset : offset+size]
		var compressed bytes.Buffer
		z := zlib.NewWriter(&compressed)
		if _, err := z.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if i > 0 && compressed.Len() < len(data) {
			data = compressed.Bytes()
		}
		entry := out[44+i*20:]
		copy(entry, table[:4])
		copy(entry[16:], table[4:8])
		be.PutUint32(entry[4:], uint32(len(out)))
		be.PutUint32(entry[8:], uint32(len(data)))
		be.PutUint32(entry[12:], size)
		out = append(out, data...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	be.PutUint32(out[8:], uint32(len(out)))
	return out
}

type fontTransport func(*http.Request) (*http.Response, error)

func (f fontTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRegressionDocumentFontsAndStyle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	raw := fixtureWOFF(t)
	plain, err := parseTTF(dejavusans.TTF, "Original")
	if err != nil {
		t.Fatal(err)
	}
	font, err := parseTTF(raw, "Compressed")
	if err != nil || font.widths != plain.widths || font.ascent != plain.ascent || font.widths['W'-32] <= font.widths['i'-32] {
		t.Fatalf("font metrics did not survive WOFF: %v", err)
	}
	for _, data := range [][]byte{raw[:30], raw[:70], raw[:len(raw)/2], []byte("wOF2unsupported")} {
		if _, err := parseTTF(data, "Broken"); err == nil {
			t.Error("accepted truncated font")
		}
	}
	old := fontHTTPTransport
	t.Cleanup(func() { fontHTTPTransport = old })
	downloads := 0
	fontHTTPTransport = fontTransport(func(r *http.Request) (*http.Response, error) {
		var body []byte
		switch r.URL.Host {
		case "fonts.googleapis.com":
			body = []byte(`@font-face {font-family:'Fixture Sans';font-weight:400;src:url(https://fixture.invalid/other.ttf);unicode-range:U+0400-04FF;}
 @font-face {font-family:'Fixture Sans';font-weight:700;font-style:italic;src:url(https://fixture.invalid/latin.woff);unicode-range:U+0000-00FF;}`)
		case "fixture.invalid":
			if r.URL.Path != "/latin.woff" {
				t.Errorf("wrong variant %s", r.URL)
			}
			downloads++
			body = raw
		default:
			t.Fatalf("unexpected font request %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	for range 2 {
		fr := newFontResolver(t.Context(), dir, nil, nil, false)
		f := fr.resolve("Fixture Sans", true, true)
		if f == nil || f.widths != plain.widths || fr.resolve("Fixture Sans", true, true) != f {
			t.Fatal("missing or inconsistent cached variant")
		}
	}
	if downloads != 1 {
		t.Errorf("downloaded same font %d times", downloads)
	}
	if err := os.WriteFile(filepath.Join(dir, "custom.woff"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	css := `@page { size: letter landscape; margin: 12pt 18pt 15pt 22pt; margin-left: 1in; background-color:#fff; footer: true; }
 @font-face {font-family:"Local Fixture";src:url("custom.woff");font-style:normal;font-weight:400;}
 body {font-family:'Local Fixture'; font-size: 13pt; color:rgb(20,30,40); line-height:1.3; margin: 3px 0; padding:4pt;}
 h1 {font-weight:700;text-align:center; border-bottom: 2pt solid #abc;}
 h2 {font-style:italic;text-align:right;}
 a {color:blue;text-decoration:underline;} code {background:#eee;} pre {padding:4px;}
 blockquote {border-left: 1px solid #333; margin-top:2mm; margin-bottom:1cm;}
 table {border:1px solid #000;} th {background:#aaa;} td {padding:1pt;} tr:nth-child(even){background:#ccc;}
 img {max-width:90%;max-height:3in;} hr {border-color:#222;} li {font-size:10pt;}`
	style := parsePDFStyleCSS(css)
	if style.pageW != 792 || style.pageH != 612 || style.marginLeft != 72 || style.body.fontSize != 13 {
		t.Fatalf("unexpected sheet %.1fx%.1f margin %.1f size %.1f", style.pageW, style.pageH, style.marginLeft, style.body.fontSize)
	}
	if err := os.WriteFile(filepath.Join(dir, "layout.css"), []byte(css), 0600); err != nil {
		t.Fatal(err)
	}
	md := "# Heading\n## Subheading\n\nA [link](https://example.test) **bold** *italic* $x^2$\n\n---\n\n1. Text\n2. Next\n\n> quoted\n\n" + strings.Repeat("More text on the next page.\n\n", 80)
	_, err = renderMarkdownToPDFCore(t.Context(), dir, md, "", "sample.pdf", "layout.css", nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "sample.pdf"))
	if err != nil || !bytes.Contains(data, []byte("/FontFile2")) || bytes.Count(data, []byte("/Type /Page ")) < 2 {
		t.Fatalf("font or page missing: %v, bytes %d", err, len(data))
	}
}

func TestPDFParagraphAlwaysAdvances(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	md := "# Heading\n\nIntro\n#tag\n>5\n####### Too deep\n> Quote\n\n#FEDERaiDE #RockLab"
	if _, err := renderMarkdownToPDFCore(ctx, t.TempDir(), md, "", "tags.pdf", "", nil, false, nil); err != nil {
		t.Fatal(err)
	}
}
