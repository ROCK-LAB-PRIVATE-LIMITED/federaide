package gitauth

import (
	"bytes"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--git-askpass-client" {
		os.Exit(RunAskpassClient(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func TestAuthenticatedGitUsesScopedAskpass(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	const token = "test-pat-keep-in-keyring"
	var authorized atomic.Int32
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skip("loopback listener blocked")
	}
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		if r.URL.Path != "/org/repo.git/info/refs" || user != "tester" || pass != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="Git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authorized.Add(1)
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		_, _ = fmt.Fprint(w, "001e# service=git-upload-pack\n00000000")
	})
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	server.StartTLS()
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "test-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", ca)
	var alerts int
	for range 2 {
		pat := []byte(token)
		out, err := RunRemote(t.Context(), t.TempDir(), server.URL+"/org/repo.git", "tester", pat,
			func() { alerts++ }, []string{"ls-remote"})
		if err != nil {
			t.Fatalf("authenticated request failed: %s %v", out, err)
		}
		if len(bytes.Trim(pat, "\x00")) != 0 {
			t.Fatal("Git command retained the token buffer")
		}
	}
	if got := authorized.Load(); got != 2 || alerts != 0 {
		t.Fatalf("authorized requests %d, alerts %d", got, alerts)
	}
}

func TestAskpassRejectsMismatchedRepository(t *testing.T) {
	alarm := filepath.Join(t.TempDir(), "alarm")
	for _, source := range []string{"https://elsewhere.test/org/one.git", "https://example.test/org/two.git", "http://example.test/org/one.git"} {
		rc := RunAskpassClient([]string{"", "", alarm, "https://git@example.test/org/one.git", fmt.Sprintf("Password for '%s': ", source)})
		if rc == 0 {
			t.Fatalf("accepted mismatched credential prompt for %s", source)
		}
		if _, err := os.Stat(alarm); err != nil {
			t.Fatal("scoped credential alarm was not written")
		}
	}
}

func TestRemoteClearsTokenAfterValidationError(t *testing.T) {
	pat := []byte("unused test token")
	if _, err := RunRemote(t.Context(), t.TempDir(), "http://example.test/repo", "", pat, nil, []string{"fetch"}); err == nil {
		t.Fatal("accepted an HTTP credential destination")
	}
	if len(bytes.Trim(pat, "\x00")) != 0 {
		t.Fatal("invalid remote retained the token buffer")
	}
}
