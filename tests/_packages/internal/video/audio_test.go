//go:build !386

package video

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/png"
	"math"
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
	withoutDictation, err := PrepareWithProgress(t.Context(), path, work, 10, nil, nil)
	if err != nil || !errors.Is(withoutDictation.AudioError, ErrSTTOff) || withoutDictation.Spectrum == "" {
		t.Fatalf("disabled dictation result = %+v, err = %v", withoutDictation, err)
	}
	calls := 0
	result, err := PrepareWithProgress(t.Context(), path, work, 10, func(_ context.Context, wav []byte) (string, error) {
		calls++
		if string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" ||
			binary.LittleEndian.Uint32(wav[24:28]) != 16000 || binary.LittleEndian.Uint16(wav[22:24]) != 1 ||
			len(wav) != 44+len(pcm) {
			t.Fatal("dictation did not receive 16 kHz mono WAV")
		}
		return "spoken words", nil
	}, nil)
	if err != nil || calls != 1 || len(result.Frames) != 0 || result.Spectrum == "" || !strings.Contains(result.Transcript, "spoken words") {
		t.Fatalf("audio = %+v, calls=%d, err=%v", result, calls, err)
	}
}

func TestAudioWaterfallKeepsFrequencyAndTimeOrderAcrossColumnMerges(t *testing.T) {
	waterfall := newAudioWaterfall()
	const firstBin = spectrumSize * 1000 / audioRate
	const lastBin = spectrumSize * 4000 / audioRate
	const samplesPerTone = spectrumHop * (waterfallWidth/2 + 20)
	for i := range 2*samplesPerTone + 1 {
		bin := firstBin
		if i >= samplesPerTone {
			bin = lastBin
		}
		waterfall.add(int16(16384 * math.Sin(2*math.Pi*float64(bin*i)/spectrumSize)))
	}

	file := filepath.Join(t.TempDir(), "waterfall.png")
	if err := savePNG(file, waterfall.image()); err != nil {
		t.Fatal(err)
	}
	if waterfall.windowsPerColumn < 2 || waterfall.windows != 2*samplesPerTone/spectrumHop+1 {
		t.Fatalf("column grouping = %d, windows = %d", waterfall.windowsPerColumn, waterfall.windows)
	}
	reader, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	img, err := png.Decode(reader)
	if err != nil {
		t.Fatal(err)
	}
	plot := waterfallPlot
	left, right := plot.Min.X+plot.Dx()/4, plot.Min.X+3*plot.Dx()/4
	low, high := plot.Max.Y-1-firstBin, plot.Max.Y-1-lastBin
	floor := waterfallColor(0)
	if img.At(left, low) == floor || img.At(left, high) != floor ||
		img.At(right, high) == floor || img.At(right, low) != floor {
		t.Fatal("expected a 1 kHz tone on the left and a 4 kHz tone higher on the right")
	}
	column := waterfall.columns[waterfall.windows/(4*waterfall.windowsPerColumn)]
	db := 10 * math.Log10(float64(column[firstBin]))
	if math.Abs(db-(-6.02)) > 0.1 {
		t.Fatalf("first tone measured %.2f dBFS, want -6.02 dBFS", db)
	}
}

func TestWaterfallIsSavedBeforeDictationFailure(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "tone-after-first-chunk.wav")
	pcm := make([]byte, 46*audioRate*2)
	for i := range audioRate {
		sample := int16(16384 * math.Sin(2*math.Pi*1000*float64(i)/audioRate))
		binary.LittleEndian.PutUint16(pcm[(45*audioRate+i)*2:], uint16(sample))
	}
	if err := os.WriteFile(source, monoWAV(pcm, audioRate), 0600); err != nil {
		t.Fatal(err)
	}
	without, err := PrepareWithProgress(t.Context(), source, dir, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	providerErr := errors.New("provider unavailable")
	calls := 0
	failed, err := PrepareWithProgress(t.Context(), source, dir, 1, func(context.Context, []byte) (string, error) {
		calls++
		paths, err := filepath.Glob(filepath.Join(dir, "video-*", "audio-waterfall.png"))
		if err != nil || len(paths) != 2 {
			t.Fatalf("waterfall was not saved before dictation: %v, %v", paths, err)
		}
		return "", providerErr
	}, nil)
	if err != nil || calls != 1 || !errors.Is(failed.AudioError, providerErr) {
		t.Fatalf("provider failure result = %+v, calls = %d, err = %v", failed, calls, err)
	}
	want, err := os.ReadFile(without.Spectrum)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(failed.Spectrum)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("provider failure changed the spectrum: %v", err)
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
					result, err := PrepareWithProgress(t.Context(), filepath.Join("..", "..", "tests", "testdata", "video", name), t.TempDir(), 3, transcribe, nil)
					if err != nil || len(result.Frames) != 3 || calls != tc.wantCalls || !errors.Is(result.AudioError, tc.wantErr) {
						t.Fatalf("video = %+v, provider called %d times, err = %v", result, calls, err)
					}
					if wantSpectrum := name != "silent.mp4"; (result.Spectrum != "") != wantSpectrum {
						t.Fatalf("spectrum path = %q, want spectrum = %t", result.Spectrum, wantSpectrum)
					}
					if tc.name == "success" && !strings.Contains(result.Transcript, tc.text) {
						t.Fatalf("missing audio text: %+v", result)
					}
				})
			}
		})
	}
}
