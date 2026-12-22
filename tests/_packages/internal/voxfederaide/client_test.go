package voxfederaide

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestAuthenticatedTLSVoiceGateway(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("request is missing the account token")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/capabilities":
			_, _ = io.WriteString(w, `{"speech":{"stream":true},"voices":["Rita","shared/Gordon"]}`)
		case "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				return
			}
			defer r.MultipartForm.RemoveAll()
			audio, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer audio.Close()
			body, err := io.ReadAll(audio)
			if err != nil || string(body) != "WAV fixture" || r.FormValue("model") != "small" {
				t.Errorf("invalid transcription upload: %v", err)
			}
			_, _ = io.WriteString(w, `{"text":"Ready to speak."}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	dir := t.TempDir()
	cert := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	recording := filepath.Join(dir, "test.wav")
	if err := os.WriteFile(recording, []byte("WAV fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(server.URL, cert, "fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	caps, err := client.Capabilities(t.Context())
	if err != nil || !caps.Speech.Stream || len(caps.Voices) != 2 {
		t.Fatalf("invalid server capabilities: %+v, %v", caps, err)
	}
	text, err := client.Transcribe(t.Context(), "small", "auto", recording)
	if err != nil || text != "Ready to speak." {
		t.Fatalf("unexpected transcription: %q, %v", text, err)
	}
}

func TestLANVoiceServerTransportAndRejectsRedirects(t *testing.T) {
	for _, address := range []string{DefaultServer, "http://[fd00::1]:8080", "http://localhost:8080"} {
		if result, err := ServerAddress(address); err != nil || result != address {
			t.Fatalf("unexpected LAN address: %q, %v", result, err)
		}
	}
	for _, address := range []string{"http://8.8.8.8:8080", "http://bad_name:8080", "http://0.0.0.0:8080"} {
		if _, err := ServerAddress(address); err == nil {
			t.Fatalf("accepted unsafe address %q", address)
		}
	}
	if url, err := ServerAddress("192.168.29.236:8080"); err != nil || url != "https://192.168.29.236:8080" {
		t.Fatalf("unexpected scheme for a bare address: %q, %v", url, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capabilities" {
			t.Error("client followed a redirect")
			return
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, t.TempDir()+"/missing-cert.pem", "fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Capabilities(t.Context()); err == nil {
		t.Fatal("expected the redirect to be rejected")
	}
}

func TestHTTPVoiceDNSOnlyReturnsPrivateDialTargets(t *testing.T) {
	private := netip.MustParseAddr("192.168.30.10")
	public := netip.MustParseAddr("203.0.113.9")
	lookup := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch host {
		case "voxfederaide":
			return nil, errors.New("no unqualified DNS record")
		case "voxfederaide.local":
			return []netip.Addr{public, private}, nil
		default:
			return []netip.Addr{public}, nil
		}
	}
	if addrs, err := lanAddresses(t.Context(), "voxfederaide", lookup); err != nil || len(addrs) != 1 || addrs[0] != private {
		t.Fatalf("LAN alias resolved to %v (%v)", addrs, err)
	}
	if _, err := lanAddresses(t.Context(), "public.example", lookup); err == nil {
		t.Fatal("public destination accepted")
	}
}
