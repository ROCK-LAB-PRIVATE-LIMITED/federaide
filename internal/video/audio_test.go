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
		if publicMediaIP(netip.MustParseAddr(bad)) {
			t.Errorf("allowed nonpublic IP %s", bad)
		}
	}
	if !publicMediaIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public IP was rejected")
	}
}
