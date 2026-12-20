package elevenlabs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/voxfederaide"
)

const (
	DefaultSpeechModel = "eleven_v4_turbo"
	DefaultSTTModel    = "scribe_v2"
	Provider           = "elevenlabs"
	DefaultEndpoint    = "https://api.elevenlabs.io"
	MP3Limit           = 12 << 20
)

var (
	ErrKey      = errors.New("ElevenLabs API key required")
	ErrVoice    = errors.New("ElevenLabs voice unavailable")
	ErrResponse = errors.New("invalid ElevenLabs response")
	voiceID     = regexp.MustCompile("^[A-Za-z0-9_-]{1,200}$")
)

type HTTPError int

func (e HTTPError) Error() string { return fmt.Sprintf("ElevenLabs HTTP %d", int(e)) }

type Client struct {
	key  string
	base string
	http *http.Client
}

func KeyName(team string) string {
	return fmt.Sprintf("elevenlabs_key_%x", sha256.Sum256([]byte(team)))
}

func ValidVoiceID(id string) bool { return voiceID.MatchString(id) }

func NewClient(key string) (*Client, error) {
	return NewClientAt(key, DefaultEndpoint)
}

func SpeechEndpoint(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return DefaultEndpoint, nil
	}
	address, err := voxfederaide.ServerAddress(value)
	if err != nil || !strings.HasPrefix(address, "https://") {
		return "", errors.New("an HTTPS ElevenLabs-compatible API origin is required")
	}
	return address, nil
}

func NewClientAt(key, endpoint string) (*Client, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 2048 || strings.ContainsAny(key, "\r\n") {
		return nil, ErrKey
	}
	endpoint, err := SpeechEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	return &Client{key: key, base: endpoint, http: &http.Client{
		Timeout:       90 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) request(ctx context.Context, method, path, contentType string, body io.Reader, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("xi-api-key", c.key)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	reply, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer reply.Body.Close()
	if reply.StatusCode/100 != 2 {
		return nil, HTTPError(reply.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(reply.Body, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, ErrResponse
	}
	return data, err
}

func (c *Client) ResolveVoice(ctx context.Context, id, pronouns string) (string, error) {
	if id != "" {
		if !voiceID.MatchString(id) {
			return "", ErrVoice
		}
		return id, nil
	}
	gender := ""
	switch strings.ToLower(strings.TrimSpace(pronouns)) {
	case "she/her", "she", "female":
		gender = "female"
	case "he/him", "he", "male":
		gender = "male"
	}
	voices, err := c.DefaultVoices(ctx)
	if err != nil {
		return "", err
	}
	first := ""
	for _, voice := range voices {
		if first == "" {
			first = voice.ID
		}
		if gender != "" && strings.EqualFold(voice.Labels["gender"], gender) {
			return voice.ID, nil
		}
	}
	if first == "" {
		return "", ErrVoice
	}
	return first, nil
}

type Voice struct {
	ID     string            `json:"voice_id"`
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
}

func (c *Client) DefaultVoices(ctx context.Context) ([]Voice, error) {
	data, err := c.request(ctx, http.MethodGet, "/v2/voices?voice_type=default&page_size=100", "", nil, 2<<20)
	if err != nil {
		return nil, err
	}
	var list struct {
		Voices []Voice `json:"voices"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, ErrResponse
	}
	return slices.DeleteFunc(list.Voices, func(voice Voice) bool { return !ValidVoiceID(voice.ID) }), nil
}

func (c *Client) Synthesize(ctx context.Context, text, voice, model string, speed float64) ([]byte, error) {
	if !voiceID.MatchString(voice) {
		return nil, ErrVoice
	}
	if model == "" {
		model = DefaultSpeechModel
	}
	if speed == 0 {
		speed = 1
	}
	body, err := json.Marshal(map[string]any{"text": text, "model_id": model, "voice_settings": map[string]float64{"speed": speed}})
	if err != nil {
		return nil, err
	}
	audio, err := c.request(ctx, http.MethodPost, "/v1/text-to-speech/"+voice+"?output_format=mp3_44100_128", "application/json", bytes.NewReader(body), MP3Limit)
	if err != nil {
		return nil, err
	}
	if len(audio) < 3 || !(bytes.HasPrefix(audio, []byte("ID3")) || audio[0] == 0xff && audio[1]&0xe0 == 0xe0) {
		return nil, ErrResponse
	}
	return audio, nil
}

func (c *Client) Transcribe(ctx context.Context, recording []byte, model string) (string, error) {
	if model == "" || model == "scribe_v1" {
		model = DefaultSTTModel
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model_id", model); err != nil {
		return "", err
	}
	file, err := form.CreateFormFile("file", "recording.wav")
	if err == nil {
		_, err = file.Write(recording)
	}
	if err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	data, err := c.request(ctx, http.MethodPost, "/v1/speech-to-text", form.FormDataContentType(), &body, 1<<20)
	if err != nil {
		return "", err
	}
	var response struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return "", ErrResponse
	}
	return strings.TrimSpace(response.Text), nil
}

func MoodSpeed(mood string) float64 {
	mood = strings.ToLower(mood)
	for _, word := range []string{"excited", "excitement", "joyful", "enthusiastic", "surprised"} {
		if strings.Contains(mood, word) {
			return 1.08
		}
	}
	for _, word := range []string{"sad", "fatigue", "tired", "relief", "calm"} {
		if strings.Contains(mood, word) {
			return 0.92
		}
	}
	return 1
}
