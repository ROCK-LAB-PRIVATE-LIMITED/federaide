package tools

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRegressionFontSubsetsAndWrap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	raw := fixtureWOFF(t)
	downloads, css := 0, 0
	http.DefaultTransport = fontTransport(func(r *http.Request) (*http.Response, error) {
		status := 200
		var body []byte
		switch {
		case strings.HasSuffix(r.URL.Path, "400.css"):
			css++
			body = []byte(`@font-face {font-family: 'Noto Sans';src:url(./files/latin.woff);unicode-range:U+0041-005A;}
@font-face {font-family: 'Noto Sans';src:url(./files/greek.woff);unicode-range:U+0300-03FF;}
@font-face {font-family: 'Noto Sans';src:url(./files/missing.woff);unicode-range:U+4E00-9FFF;}
@font-face {font-family: 'Noto Sans';src:url(./files/../wrong.woff);unicode-range:U+0300-03FF;}`)
		case strings.HasSuffix(r.URL.Path, "/greek.woff"):
			downloads++
			body = raw
		case strings.HasSuffix(r.URL.Path, "/missing.woff"):
			status = 404
		default:
			t.Fatal("unexpected subset", r.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	for range 2 {
		cat := newFontResolver(t.Context(), t.TempDir(), nil, nil, false).unicodeFonts()
		f := &cat.noto
		f.ctx = t.Context()
		face := f.fetch(cat, 'α', "α", "Noto Sans")
		if face == nil {
			t.Fatal("no matching face", css, downloads)
		}
		word := strings.Repeat("α\u0301β", 32)
		for _, code := range []bool{true, false} {
			parts := splitWideShapedChunk(wordChunk{text: word, code: code, shaped: face.shape(word)}, 12, 42)
			var joined strings.Builder
			for _, piece := range parts {
				if !utf8.ValidString(piece.text) || strings.HasPrefix(piece.text, "\u0301") || piece.width > 43 || piece.width <= 0 || piece.code != code {
					t.Fatal("broken grapheme or width", piece.text, piece.width)
				}
				joined.WriteString(piece.text)
			}
			if joined.String() != word || len(parts) < 2 {
				t.Fatal("wrap dropped text")
			}
		}
		f.cjkLanguages = []string{"Noto Sans JP", "Noto Sans JP"}
		if f.fetch(cat, '界', "界", "Noto Sans JP") != nil {
			t.Fatal("missing glyph")
		}
		n := css
		if f.fetch(cat, '界', "界", "Noto Sans JP") != nil || css != n {
			t.Fatal("failed subsets retried")
		}
	}
	if downloads != 1 {
		t.Fatal("font not reused", downloads)
	}
}
