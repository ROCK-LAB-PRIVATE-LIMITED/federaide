//go:build !windows

package voxfederaide

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type regSpeechTransport func(*http.Request) (*http.Response, error)

func (f regSpeechTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRegressionPlayback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	out := filepath.Join(dir, "data")
	t.Setenv("TEST_AUDIO", out)
	player := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho \"$*\" > \"$TEST_AUDIO.args\"\n/bin/cat > \"$TEST_AUDIO\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	player("mpv")
	if err := PlayMP3(ctx, strings.NewReader("example")); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(out + ".args")
	if err != nil || !bytes.Contains(args, []byte("--demuxer-lavf-format=mp3")) {
		t.Fatal(string(args), err)
	}
	player("ffplay")
	wav := WAV(make([]byte, 3200))
	reply := wav
	mime := "audio/wav"
	stream := false
	c := &Client{endpoint: "https://example.invalid", token: "fixture", http: &http.Client{Transport: regSpeechTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var s Speech
		if json.NewDecoder(r.Body).Decode(&s) != nil || s.Stream != stream || s.Input != "hello" || r.Header.Get("Authorization") != "Bearer fixture" || (s.Instructions != "") != (r.URL.Path == guidedSpeechPath) {
			t.Error("speech request", s, r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(bytes.NewReader(reply))}, nil
	})}}
	s := Speech{Input: "hello", Voice: "sample", Instructions: "quiet", Stream: true}
	if b, e := c.Synthesize(ctx, s); e != nil || !bytes.Equal(b, wav) {
		t.Fatal(e)
	}
	s.Instructions = ""
	reply = []byte("not wav")
	if _, e := c.Synthesize(ctx, s); e == nil {
		t.Fatal("bad header accepted")
	}
	reply = wav
	mime = "text/plain"
	if _, e := c.Synthesize(ctx, s); e == nil {
		t.Fatal("bad mime accepted")
	}
	mime = "audio/x-wav"
	stream = true
	started := 0
	if e := c.SpeakWithProgress(ctx, s, func() { started++ }); e != nil {
		t.Fatal(e)
	}
	data, e := readAudio(out, int64(len(wav)))
	if e != nil || started != 1 || !bytes.Equal(wav, data) {
		t.Fatal(e, started, len(data))
	}
	if _, e := readAudio(out, 12); e == nil {
		t.Fatal("limit ignored")
	}
}
