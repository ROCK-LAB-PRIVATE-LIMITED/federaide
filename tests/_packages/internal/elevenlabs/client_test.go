package elevenlabs

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSpeechAndTranscriptionRequests(t *testing.T) {
	client, err := NewClient("test-key")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	client.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "api.elevenlabs.io" || r.Header.Get("xi-api-key") != "test-key" {
			t.Fatalf("bad provider request: %s", r.URL)
		}
		paths = append(paths, r.URL.Path)
		response := ""
		switch r.URL.Path {
		case "/v2/voices":
			response = `{"voices":[{"voice_id":"first"},{"voice_id":"second","labels":{"gender":"female"}}]}`
		case "/v1/text-to-speech/second":
			var body struct {
				Text     string             `json:"text"`
				Model    string             `json:"model_id"`
				Settings map[string]float64 `json:"voice_settings"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != DefaultSpeechModel || body.Text != "Check-in — ready." || body.Settings["speed"] != 1.08 || r.URL.Query().Get("output_format") != "mp3_44100_128" {
				t.Fatalf("bad speech body: %+v (%v)", body, err)
			}
			response = "ID3sample"
		case "/v1/speech-to-text":
			if err := r.ParseMultipartForm(4096); err != nil || r.FormValue("model_id") != DefaultSTTModel {
				t.Fatalf("bad transcription form: %v", err)
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			audio, err := io.ReadAll(file)
			if err != nil || header.Filename != "recording.wav" || !bytes.Equal(audio, []byte("RIFFtest")) {
				t.Fatalf("bad recording: %q (%v)", audio, err)
			}
			response = `{"text":" hello "}`
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})
	voice, err := client.ResolveVoice(t.Context(), "", "she/her")
	if err != nil || voice != "second" {
		t.Fatalf("voice: %q (%v)", voice, err)
	}
	audio, err := client.Synthesize(t.Context(), "Check-in — ready.", voice, "", MoodSpeed("excited"))
	if err != nil || string(audio) != "ID3sample" {
		t.Fatalf("audio: %q (%v)", audio, err)
	}
	line, err := client.Transcribe(t.Context(), []byte("RIFFtest"), "scribe_v1")
	if err != nil || line != "hello" || len(paths) != 3 {
		t.Fatalf("transcript: %q (%v), requests %v", line, err, paths)
	}
}
