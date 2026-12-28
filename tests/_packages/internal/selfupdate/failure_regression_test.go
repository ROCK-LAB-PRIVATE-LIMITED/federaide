package selfupdate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

type regDownload func(*http.Request) (*http.Response, error)

func (f regDownload) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRegressionIncompleteUpdate(t *testing.T) {
	for _, v := range []struct {
		a, b string
		want bool
	}{{"v1.9.9", "v1.10.0", false}, {"v1.2.2", "v1.2.2", false}, {"v1.1.3", "v1.1.2", true}, {"v2.0.0", "v1.999.999", true}} {
		if newer(v.a, v.b) != v.want {
			t.Fatal(v)
		}
	}
	if path, err := Executable(); err != nil || !filepath.IsAbs(path) {
		t.Fatal(path, err)
	}
	if _, err := get(t.Context(), http.DefaultClient, ":bad-url"); err == nil {
		t.Fatal("invalid update URL")
	}
	const tag = "v9999.1.2"
	asset, e := assetName(tag, false)
	iphone := e != nil
	if e != nil {
		asset = "federaide-iphone-" + tag
	}
	for _, failure := range []string{"network", "release", "manifest", "bad manifest", "missing dest", "asset", "stream", "cancel", "replace"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, "installed")
			if failure == "replace" {
				if err := os.Mkdir(dest, 0700); err != nil {
					t.Fatal(err)
				}
			} else if failure != "missing dest" {
				if e := os.WriteFile(dest, []byte("old"), 0700); e != nil {
					t.Fatal(e)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			client := &http.Client{Transport: regDownload(func(r *http.Request) (*http.Response, error) {
				calls++
				const project = "ROCK-LAB-PRIVATE-LIMITED/federaide"
				const download = "https://github.com/" + project + "/releases/download/" + tag + "/"
				want := []string{"https://api.github.com/repos/" + project + "/releases/latest", download + "checksums.txt", download + asset}
				if calls > len(want) || r.URL.String() != want[calls-1] {
					t.Fatalf("unexpected update request %d: %s", calls, r.URL)
				}
				var data io.Reader
				status := 200
				switch calls {
				case 1:
					if failure == "network" {
						return nil, errors.New("offline")
					}
					s := fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"size":3}]}`, tag, asset)
					if failure == "release" {
						s = "{"
					}
					data = strings.NewReader(s)
				case 2:
					data = strings.NewReader(fmt.Sprintf("%x  %s", sha256.Sum256([]byte("new")), asset))
					if failure == "manifest" {
						status = 404
					} else if failure == "bad manifest" {
						data = iotest.ErrReader(io.ErrUnexpectedEOF)
					}
				case 3:
					data = strings.NewReader("new")
					switch failure {
					case "asset":
						status = 503
					case "stream":
						data = iotest.ErrReader(io.ErrUnexpectedEOF)
					case "cancel":
						cancel()
					}
				default:
					t.Fatal("unexpected request")
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(data)}, nil
			})}
			if tag, e := InstallLatest(ctx, client, dest, iphone, &Progress{}); e == nil || tag != "" {
				t.Fatal("reported success")
			}
			want := 3
			if failure == "network" || failure == "release" {
				want = 1
			} else if failure == "manifest" || failure == "bad manifest" || failure == "missing dest" {
				want = 2
			}
			if calls != want {
				t.Fatalf("stopped at request %d, want %d", calls, want)
			}
			if failure != "missing dest" && failure != "replace" {
				b, e := os.ReadFile(dest)
				if e != nil || string(b) != "old" {
					t.Fatal("old version lost")
				}
			}
			if paths, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".federaide-update-*")); len(paths) != 0 {
				t.Fatal("staging leaked")
			}
		})
	}
}
