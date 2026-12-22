package tests

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/elevenlabs"
)

func TestSpeechProviderRejectsInvalidResponsesAndRedirects(t *testing.T) {
	for _, key := range []string{"", "line\nbreak", strings.Repeat("x", 2049)} {
		if _, err := elevenlabs.NewClient(key); !errors.Is(err, elevenlabs.ErrKey) {
			t.Errorf("invalid key accepted: %v", err)
		}
	}
	if _, err := elevenlabs.NewClientAt("fixture", "http://example.test"); err == nil {
		t.Fatal("insecure endpoint accepted")
	}
	c, err := elevenlabs.NewClientAt("fixture", "https://speech.invalid")
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	status := 200
	body := `{"voices":[{"voice_id":"bad/path"},{"voice_id":"first","labels":{"gender":"female"}},{"voice_id":"second","labels":{"gender":"male"}}]}`
	calls := 0
	http.DefaultTransport = embeddingTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "speech.invalid" || r.Header.Get("xi-api-key") != "fixture" {
			t.Fatal("provider credential routed incorrectly")
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://elsewhere.invalid"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for pronouns, want := range map[string]string{"he/him": "second", "she/her": "first", "they/them": "first"} {
		if got, err := c.ResolveVoice(t.Context(), "", pronouns); err != nil || got != want {
			t.Errorf("resolved %s to %s: %v", pronouns, got, err)
		}
	}
	if got, err := c.ResolveVoice(t.Context(), "manual", ""); got != "manual" || err != nil || calls != 3 {
		t.Error("explicit voice triggered discovery")
	}
	if _, err := c.ResolveVoice(t.Context(), "bad/path", ""); !errors.Is(err, elevenlabs.ErrVoice) {
		t.Error("invalid voice accepted")
	}
	body = `{"voices":[]}`
	if _, err := c.ResolveVoice(t.Context(), "", ""); !errors.Is(err, elevenlabs.ErrVoice) {
		t.Error("empty catalog accepted")
	}
	body = "not audio or JSON"
	if _, err := c.ResolveVoice(t.Context(), "", ""); !errors.Is(err, elevenlabs.ErrResponse) {
		t.Error("invalid catalog accepted")
	}
	if _, err := c.Synthesize(t.Context(), "hello", "manual", "", 0); !errors.Is(err, elevenlabs.ErrResponse) {
		t.Error("invalid audio accepted")
	}
	if _, err := c.Transcribe(t.Context(), []byte("wav"), ""); !errors.Is(err, elevenlabs.ErrResponse) {
		t.Error("invalid transcript accepted")
	}
	body = strings.Repeat("x", 1<<20+1)
	if _, err := c.Transcribe(t.Context(), []byte("wav"), ""); !errors.Is(err, elevenlabs.ErrResponse) {
		t.Error("oversized transcript accepted")
	}
	status = 302
	if _, err := c.Synthesize(t.Context(), "test", "manual", "", 1); !errors.Is(err, elevenlabs.HTTPError(302)) {
		t.Errorf("unexpected redirect result: %v", err)
	}
}
