//go:build !386

package video

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rock-lab/fedlite/internal/publichttp"
)

func TestAudioAttachmentGoesToDictationAsWAV(t *testing.T) {
	work := t.TempDir()
	path := filepath.Join(work, "voice.wav")
	pcm := make([]byte, 32000)
	binary.LittleEndian.PutUint16(pcm[200:], 12000)
	if err := os.WriteFile(path, monoWAV(pcm, 16000), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(t.Context(), path, work, 10, nil); !errors.Is(err, ErrSTTOff) {
		t.Fatalf("disabled dictation returned %v", err)
	}
	calls := 0
	result, err := Prepare(t.Context(), path, work, 10, func(_ context.Context, wav []byte) (string, error) {
		calls++
		if string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" ||
			binary.LittleEndian.Uint32(wav[24:28]) != 16000 || binary.LittleEndian.Uint16(wav[22:24]) != 1 ||
			len(wav) != 44+len(pcm) {
			t.Fatal("dictation did not receive 16 kHz mono WAV")
		}
		return "spoken words", nil
	})
	if err != nil || calls != 1 || len(result.Frames) != 0 || !strings.Contains(result.Transcript, "spoken words") {
		t.Fatalf("audio = %+v, calls=%d, err=%v", result, calls, err)
	}
}

func TestPublicMediaAddressChecks(t *testing.T) {
	for _, bad := range []string{"127.0.0.1", "169.254.169.254", "192.168.1.4", "100.64.1.4", "::1", "fd00::1", "64:ff9b::7f00:1"} {
		if publichttp.IsPublicIP(netip.MustParseAddr(bad)) {
			t.Errorf("allowed nonpublic IP %s", bad)
		}
	}
	if !publichttp.IsPublicIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public IP was rejected")
	}
}

func TestVideoTranscriptionKeepsSampledFrames(t *testing.T) {
	providerFailure := errors.New("provider refused the audio")
	for _, name := range []string{"tone.mp4", "tone.webm", "silent.mp4"} {
		t.Run(name, func(t *testing.T) {
			type testCase struct {
				name, text           string
				providerErr, wantErr error
				wantCalls            int
			}
			tests := []testCase{
				{"success", "spoken words", nil, nil, 1},
				{"failure", "", providerFailure, providerFailure, 1},
				{"empty", " ", nil, ErrNoSpeech, 1},
				{"disabled", "", nil, ErrSTTOff, 0},
			}
			if name == "silent.mp4" {
				tests = []testCase{{"no track", "", nil, ErrNoAudio, 0}}
			}
			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					calls := 0
					var transcribe Transcriber
					if tc.name != "disabled" {
						transcribe = func(_ context.Context, wav []byte) (string, error) {
							calls++
							if len(wav) < 16000 || binary.LittleEndian.Uint32(wav[24:28]) != 16000 || binary.LittleEndian.Uint16(wav[22:24]) != 1 {
								t.Fatal("provider did not receive converted mono WAV")
							}
							return tc.text, tc.providerErr
						}
					}
					result, err := Prepare(t.Context(), filepath.Join("testdata", name), t.TempDir(), 3, transcribe)
					if err != nil || len(result.Frames) != 3 || calls != tc.wantCalls || !errors.Is(result.AudioError, tc.wantErr) {
						t.Fatalf("video = %+v, provider called %d times, err = %v", result, calls, err)
					}
					if tc.name == "success" && !strings.Contains(result.Transcript, tc.text) {
						t.Fatalf("missing audio text: %+v", result)
					}
				})
			}
		})
	}
}
