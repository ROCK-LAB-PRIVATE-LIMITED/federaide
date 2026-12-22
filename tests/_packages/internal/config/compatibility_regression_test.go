package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestRegressionGlobalSettingsRepair(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	file := GlobalSettingsFile()
	if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
		t.Fatal(e)
	}
	for width, want := range map[int]int{-1: 80, 1: 20, 65: 65, 150: 100} {
		v := GlobalSettings{ChatWidthPercent: width, ChatAlignment: "invalid", EmbeddingProvider: "bad", ToolOutputContextLines: -1, MeshPollInterval: 2}
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(file, b, 0600); e != nil {
			t.Fatal(e)
		}
		g := LoadGlobalSettings()
		if g.ChatWidthPercent != want || g.ChatAlignment != "user_right" || g.ToolOutputContextLines != 20 || g.KeepVerbatimCount < 1 || g.ToolResultVisibility != "private" {
			t.Fatal("unsafe chat defaults", width, g.ChatWidthPercent, g.ChatAlignment, g.ToolResultVisibility)
		}
		if g.MeshPollInterval < 10 || g.MeshDispatchWaitSeconds < 10 || g.StreamRetryDelay <= 0 || g.MaxAPIRetries <= 0 {
			t.Fatal("unbounded polling")
		}
		if g.EmbeddingProvider != DefaultEmbeddingProvider() || g.EmbeddingModel == "" || g.ScraperTimeout <= 0 || g.ScraperMaxBytes <= 0 || g.ScraperMaxTokens <= 0 || g.SearchProvider == "" || g.MaxSearchResults <= 0 {
			t.Fatal("provider defaults")
		}
	}
}
func TestRegressionSecretCodec(t *testing.T) {
	for _, in := range []string{"\"\\b\\f\\n\\r\\t\\/\\\\\\\"\"", "\"\\ud83d\\ude80\"", "\"\\u0090\\u00AF\\u00af\"", "\"\\ud83d\\u007a\"", "\"\\uDC00\""} {
		var want string
		var s SecretBytes
		if e := json.Unmarshal([]byte(in), &want); e != nil {
			t.Fatal(e)
		}
		if e := s.UnmarshalJSON([]byte(in)); e != nil || string(s) != want {
			t.Fatal("decode", in, e)
		}
		var got string
		if e := json.Unmarshal(QuoteSecret(s), &got); e != nil || got != want {
			t.Fatal("encode", in, e)
		}
	}
	for _, in := range []string{"null", "\"\\z\"", "\"\\u000q\"", "\"\\u01\"", "\"\\\""} {
		raw := []byte("old fixture")
		s := SecretBytes(raw)
		if e := s.UnmarshalJSON([]byte(in)); e == nil || s != nil || !bytes.Equal(raw, make([]byte, len(raw))) {
			t.Fatal("invalid value retained", in)
		}
	}
}
func TestRegressionFileRedaction(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := NewPaths(t.TempDir())
	k := NewKeystore(p, false)
	if e := k.Unlock("password"); e != nil {
		t.Fatal(e)
	}
	const value = "test-only-redaction-value"
	if e := k.UpdateManagedSecret(p.TeamDir(), "example", []byte(value)); e != nil {
		t.Fatal(e)
	}
	f, e := k.ManagedSecretFilter(p.TeamDir())
	if e != nil {
		t.Fatal(e)
	}
	args := map[string]any{"nested": []any{value, "normal"}}
	b, e := json.Marshal(f.RedactArguments(args))
	if e != nil || bytes.Contains(b, []byte(value)) || !bytes.Contains(b, []byte("normal")) || args["nested"].([]any)[0] != value {
		t.Fatal("argument redaction")
	}
	if f.RedactArguments(map[string]any{"unsupported": make(chan int)}) != nil {
		t.Fatal("invalid arguments exposed")
	}
	var out bytes.Buffer
	for _, jsonFile := range []bool{true, false} {
		out.Reset()
		if e = f.CopyRedactedFile(&out, strings.NewReader("{\"key\":\""+value+"\"}"), jsonFile); e != nil || strings.Contains(out.String(), value) || !json.Valid(out.Bytes()) {
			t.Fatal("redaction failed", e)
		}
	}
	out.Reset()
	if e = f.CopyRedactedFile(&out, strings.NewReader(value+"\x00"), false); e == nil || out.Len() != 0 {
		t.Fatal("binary exported")
	}
	failure := errors.New("read error")
	if e = f.CopyRedactedFile(&out, iotest.ErrReader(failure), true); !errors.Is(e, failure) {
		t.Fatal(e)
	}
}
