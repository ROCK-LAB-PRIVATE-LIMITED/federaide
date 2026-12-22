package llm

import (
	"context"
	"encoding/base64"
	"errors"
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type regHTTP func(*http.Request) (*http.Response, error)

func (f regHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRegressionOAuthLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ks := config.NewKeystore(config.NewPaths(t.TempDir()), false)
	if err := ks.Unlock("test password"); err != nil {
		t.Fatal(err)
	}
	store := NewOAuthTokenStore(ks)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	refreshes := 0
	reject := false
	http.DefaultTransport = regHTTP(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		payload := string(body)
		status := 200
		reply := ""
		switch r.URL.String() {
		case ChatGPTDeviceCodeURL:
			reply = `{"device_code":"device-id","user_code":"example","verification_uri":"https://example.invalid/verify","interval":"1"}`
		case ChatGPTDeviceTokenURL:
			if !strings.Contains(payload, "device-id") {
				t.Fatal("missing device id")
			}
			reply = `{"authorization_code":"example-code","code_verifier":"fixture-verifier"}`
		case ChatGPTTokenURL:
			if strings.Contains(payload, "grant_type=refresh_token") {
				refreshes++
				if !strings.Contains(payload, "fixture-refresh") {
					t.Fatal("missing refresh")
				}
				reply = `{"access_token":"renewed","expires_in":3600}`
				if reject {
					status = 400
					reply = "expired"
				}
			} else {
				if !strings.Contains(payload, "example-code") || !strings.Contains(payload, "fixture-verifier") {
					t.Fatal("missing exchange parameters")
				}
				claims := base64.RawURLEncoding.EncodeToString([]byte(`{"` + ChatGPTClaimsNamespace + `":{"chatgpt_account_id":"test-account"}}`))
				reply = `{"access_token":"fixture-access","refresh_token":"fixture-refresh","id_token":"header.` + claims + `.fixture","expires_in":3600}`
			}
		case ChatGPTCodexResponsesURL:
			if r.Header.Get("Authorization") != "Bearer renewed" || r.Header.Get("chatgpt-account-id") != "test-account" || strings.Contains(payload, "private-note") || !strings.Contains(payload, "clean") {
				t.Fatal("unexpected routing or unredacted body")
			}
			reply := "data: " + `{"type":"response.output_text.delta","delta":"hello"}` + "\n\ndata: " + `{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}]}}` + "\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
		default:
			t.Fatal("unexpected endpoint", r.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	if store.HasValidToken(ctx) {
		t.Fatal("unexpected credentials")
	}
	child, stop := context.WithCancel(ctx)
	defer stop()
	if err := store.RunDeviceAuth(child, func(uri, code string) { stop() }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	prompted := false
	if err := store.RunDeviceAuth(ctx, func(uri, code string) { prompted = uri == "https://example.invalid/verify" && code == "example" }); err != nil || !prompted {
		t.Fatal("device login", err)
	}
	tok, err := store.GetToken(ctx)
	if err != nil || tok.AccountID != "test-account" || tok.IsExpired() {
		t.Fatal("session missing", err)
	}
	expire := func() {
		tok.ExpiresAt = time.Now().Add(-time.Hour)
		if err := store.SaveToken(tok); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	for _, stream := range []bool{true, false} {
		resp, err := executeCodexRoundTrip(ctx, store, []byte(`{"model":"fixture","messages":[{"role":"user","content":"private-note"}]}`), stream, func(b []byte) ([]byte, error) {
			return []byte(strings.ReplaceAll(string(b), "private-note", "clean")), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), "hello") || strings.Contains(string(b), "[DONE]") != stream {
			t.Fatal(string(b))
		}
	}
	if refreshes != 1 {
		t.Fatal("refresh not reused")
	}
	expire()
	reject = true
	if _, err := store.GetToken(ctx); err == nil || store.HasValidToken(ctx) || refreshes != 2 {
		t.Fatal("failed refresh retained")
	}
}
