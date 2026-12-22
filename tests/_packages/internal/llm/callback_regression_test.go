package llm

import (
	"github.com/rock-lab/fedlite/internal/config"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRegressionLocalCallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:1455")
	if err != nil {
		t.Skip("local callback port unavailable", err)
	}
	ln.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ks := config.NewKeystore(config.NewPaths(t.TempDir()), false)
	if err := ks.Unlock("test password"); err != nil {
		t.Fatal(err)
	}
	store := NewOAuthTokenStore(ks)
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	exchanges := 0
	http.DefaultTransport = regHTTP(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.URL.String() != ChatGPTTokenURL || r.FormValue("code") != "example-code" || r.FormValue("code_verifier") == "" || r.FormValue("redirect_uri") != "http://localhost:1455/auth/callback" {
			t.Fatal("wrong token exchange")
		}
		exchanges++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"fixture","refresh_token":"test","expires_in":3600}`))}, nil
	})
	browser := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, tc := range []struct{ query, want string }{{"state=wrong", "state mismatch"}, {"error=denied", "denied"}, {"scope=none", "code"}, {"code=example-code", ""}} {
		err := store.RunLocalCallbackAuth(t.Context(), func(link, code string) {
			if link != "http://localhost:1455/login" || code != "" {
				t.Fatal("unexpected prompt")
			}
			const base = "http://127.0.0.1:1455"
			resp, e := browser.Get(base + "/login")
			if e != nil {
				t.Fatal(e)
			}
			resp.Body.Close()
			loc, e := resp.Location()
			if e != nil || loc.Query().Get("state") == "" || loc.Query().Get("code_challenge_method") != "S256" {
				t.Fatal("missing redirect parameters", e)
			}
			resp, e = browser.Get(base + "/auth/callback?" + tc.query + "&state=" + loc.Query().Get("state"))
			if e != nil {
				t.Fatal(e)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatal(resp.Status)
			}
		})
		if tc.want == "" {
			if err != nil || !store.HasValidToken(t.Context()) {
				t.Fatal("login failed", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.want) || exchanges != 0 {
			t.Fatal(tc, err, exchanges)
		}
	}
	if exchanges != 1 {
		t.Fatal(exchanges)
	}
}
