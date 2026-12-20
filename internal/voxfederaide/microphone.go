package voxfederaide

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/coder/websocket"
	"github.com/rock-lab/fedlite/internal/i18n"
)

const sampleRate = 16000
const pcmFrame = 3200 // 100 ms of mono PCM16

func WAV(pcm []byte) []byte {
	wav := make([]byte, 44+len(pcm))
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(pcm)+36))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], sampleRate)
	binary.LittleEndian.PutUint32(wav[28:], sampleRate*2)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], uint32(len(pcm)))
	copy(wav[44:], pcm)
	return wav
}

type WakewordStream struct {
	conn *websocket.Conn
}

func (c *Client) Wakeword(ctx context.Context) (*WakewordStream, error) {
	endpoint := "ws" + strings.TrimPrefix(c.endpoint, "http") + "/v1/audio/wakeword"
	header := make(http.Header)
	header.Set("Authorization", "Bearer "+c.token)
	conn, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: c.http, HTTPHeader: header})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(4096)
	return &WakewordStream{conn}, nil
}

func (s *WakewordStream) Close() { _ = s.conn.CloseNow() }

func (s *WakewordStream) Send(ctx context.Context, frame []byte) error {
	return s.conn.Write(ctx, websocket.MessageBinary, frame)
}

func (s *WakewordStream) Reset(ctx context.Context) error {
	return s.conn.Write(ctx, websocket.MessageText, []byte("reset"))
}

type WakewordEvent struct {
	Text, Action, Target string
}

func (s *WakewordStream) Configure(ctx context.Context, triggers map[string]string, names []string) error {
	data, err := json.Marshal(struct {
		Triggers map[string]string `json:"triggers,omitempty"`
		Agents   []string          `json:"agents,omitempty"`
	}{triggers, names})
	if err != nil {
		return err
	}
	return s.conn.Write(ctx, websocket.MessageText, data)
}

func (s *WakewordStream) Read(ctx context.Context) (WakewordEvent, error) {
	var event WakewordEvent
	_, data, err := s.conn.Read(ctx)
	if err != nil {
		return event, err
	}
	err = json.Unmarshal(data, &event)
	return event, err
}

func readDesignedVoice(source io.Reader) ([]byte, error) {
	const designAudioLimit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(source, designAudioLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) < 44 || len(data) > designAudioLimit || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, errors.New(i18n.T("voice_design_audio_invalid", "VoxFederaide returned an invalid or oversized voice design preview."))
	}
	return data, nil
}

func (c *Client) Design(ctx context.Context, sample, directions string) ([]byte, error) {
	resp, err := c.voiceJSON(ctx, http.MethodPost, "/v1/audio/design", map[string]string{"input": sample, "instructions": directions})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return readDesignedVoice(resp.Body)
}

func (c *Client) SaveVoice(ctx context.Context, name string, wav []byte, sample string) error {
	resp, err := c.voiceJSON(ctx, http.MethodPut, "/v1/voices/"+name+"/design", map[string]any{"audio": wav, "sample": sample})
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func (c *Client) voiceJSON(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return c.request(ctx, method, path, "application/json", bytes.NewReader(data))
}
