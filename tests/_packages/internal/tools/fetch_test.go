package tools

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchURLTreatsCloudflareChallengeAsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/challenge":
			w.Header().Set("cf-mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("private challenge payload"))
		case "/missing":
			http.NotFound(w, r)
		default:
			w.Header().Set("Server", "cloudflare")
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<p>Public article</p>"))
		}
	}))
	defer server.Close()

	challenge := FetchURL(t.Context(), server.URL+"/challenge", nil)
	if !strings.Contains(challenge, "Cloudflare browser challenge") || strings.Contains(challenge, "private challenge payload") {
		t.Fatalf("unexpected challenge result: %q", challenge)
	}
	if got := FetchURL(t.Context(), server.URL+"/missing", nil); got != "Error fetching URL: HTTP 404" {
		t.Fatalf("unexpected ordinary HTTP error: %q", got)
	}
	if got := FetchURL(t.Context(), server.URL, nil); got != "Public article" {
		t.Fatalf("unexpected public page result: %q", got)
	}
}
