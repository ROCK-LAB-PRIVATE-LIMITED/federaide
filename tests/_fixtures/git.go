package fixtures

import (
	"encoding/pem"

	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"testing"
)

func GitService(t *testing.T) (string, string) {
	if runtime.GOOS == "windows" {
		t.Skip("CGI fixture requires Unix")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git unavailable")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	root := t.TempDir()
	for _, name := range []string{"relay.git", "team.git", "workspace.git"} {
		remote := filepath.Join(root, name)
		for _, args := range [][]string{{"init", "--bare", "--initial-branch=main", remote}, {"-C", remote, "config", "http.receivepack", "true"}} {
			if out, e := exec.Command(git, args...).CombinedOutput(); e != nil {
				t.Fatal(e, string(out))
			}
		}
	}
	server := httptest.NewTLSServer(&cgi.Handler{Path: git, Args: []string{"http-backend"}, Dir: root, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}})
	t.Cleanup(server.Close)
	ca := filepath.Join(root, "ca.pem")
	if err = os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", ca)
	return server.URL, root
}
