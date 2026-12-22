//go:build !windows

package voxfederaide

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRegressionCaptureFrames(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	input := "-f pulse -i default"
	if runtime.GOOS == "darwin" {
		input = "-f avfoundation -i :0"
	}
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
 *"%s -ar 16000 -ac 1 -flush_packets 1 -f s16le pipe:1") ;;
 *) echo unexpected parameters >&2;exit 1;;
esac
printf '%%0*d' %d 0
`, input, pcmFrame+5)
	path := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	if err := recordFFmpeg(t.Context(), "", func(b []byte) error { sizes = append(sizes, len(b)); return nil }); err != nil || !slices.Equal(sizes, []int{pcmFrame, 4}) {
		t.Fatal(err, sizes)
	}
	stop := errors.New("consumer stopped")
	if err := recordFFmpeg(t.Context(), "", func([]byte) error { return stop }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho unavailable >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if e := recordFFmpeg(t.Context(), "alsa:fixture", func([]byte) error { return nil }); e == nil || !strings.Contains(e.Error(), "unavailable") {
		t.Fatal(e)
	}
}
func TestRegressionUnicodeSpeech(t *testing.T) {
	for _, tc := range []struct {
		s    string
		n    int
		want []string
	}{{"  ", 3, nil}, {"界🚀é", 0, []string{"界", "🚀", "é"}}, {" world hello", 8, []string{"world", "hello"}}, {"abcde", 3, []string{"abc", "de"}}} {
		if got := SpeechChunks(tc.s, tc.n); !slices.Equal(got, tc.want) {
			t.Fatal(tc, got)
		}
	}
}
