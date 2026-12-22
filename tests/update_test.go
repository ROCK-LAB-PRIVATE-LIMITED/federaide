package tests

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/rock-lab/fedlite"
	"github.com/rock-lab/fedlite/internal/selfupdate"
	"github.com/rock-lab/fedlite/internal/tui"
)

func TestUpdateInstallsOnlyVerifiedRelease(t *testing.T) {
	const asset = "federaide-iphone-v999.0.0"
	const payload = "release binary"
	for _, downloaded := range []string{payload, payload[:4], strings.Repeat("!", len(payload))} {
		t.Run(downloaded, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "federaide")
			if err := os.WriteFile(dest, []byte("original"), 0755); err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: embeddingTransport(func(req *http.Request) (*http.Response, error) {
				var data string
				switch filepath.Base(req.URL.Path) {
				case "latest":
					data = fmt.Sprintf(`{"tag_name":"v999.0.0","assets":[{"name":"%s","size":%d}]}`, asset, len(payload))
				case "checksums.txt":
					data = fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(payload)), asset)
				case asset:
					data = downloaded
				default:
					return nil, fmt.Errorf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
			})}
			var progress selfupdate.Progress
			tag, err := selfupdate.InstallLatest(t.Context(), client, dest, true, &progress)
			want := "original"
			if downloaded == payload {
				want = payload
				if err != nil || tag != "v999.0.0" {
					t.Fatalf("install: tag %q, error %v", tag, err)
				}
			} else if err == nil {
				t.Fatal("accepted a bad release")
			}
			got, err := os.ReadFile(dest)
			if err != nil || string(got) != want {
				t.Fatalf("installed contents %q, error %v", got, err)
			}
			entries, err := os.ReadDir(filepath.Dir(dest))
			if err != nil || len(entries) != 1 {
				t.Fatalf("staging cleanup: %v, %v", entries, err)
			}
			if progress.Bytes.Load() != int64(len(downloaded)) || progress.Total.Load() != int64(len(payload)) {
				t.Fatal("incorrect progress")
			}
		})
	}
}

func TestVersionBrandPlacement(t *testing.T) {
	old := tui.IsIPhoneMode()
	t.Cleanup(func() { tui.SetIPhoneMode(old) })
	for _, iphone := range []bool{false, true} {
		tui.SetIPhoneMode(iphone)
		m, _, _ := newChatTestModel(t)
		for _, w := range []int{79, 40} {
			m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
			frame := ansi.Strip(m.View())
			rows := strings.Split(frame, "\n")
			row := rows[0]
			if iphone {
				row = rows[len(rows)-1]
			}
			label := "FEDERaiDE " + fedlite.Version() + " "
			if ansi.StringWidth(row) != w || row != label+strings.Repeat("╱", w-len(label)) || (!iphone && strings.Contains(frame, "FEDERaiDE-LITE")) || strings.Count(frame, label) != 1 {
				t.Fatalf("iphone=%v width=%d branding %q", iphone, w, row)
			}
		}
	}
}
