package fedvoice

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

const DefaultServer = "http://fedvoice:8080"
const audioLimit = 16 << 20
const guidedSpeechPath = "/v1/audio/speech/guided"

var ErrGuidanceUnavailable = errors.New("FedVoice guidance is unavailable")

type HTTPError struct {
	Status int
	Detail string
}

func (e HTTPError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("FedVoice HTTP %d", e.Status)
	}
	return fmt.Sprintf("FedVoice HTTP %d: %s", e.Status, e.Detail)
}

var lanHostname = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.?$`)
var voiceIdentifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)

func ValidIdentifier(value string) bool { return voiceIdentifier.MatchString(value) }

// AgentVoiceID keeps ordinary agent names and gives other names a stable ID
// within the account's private voice library.
func AgentVoiceID(agent string) string {
	if ValidIdentifier(agent) {
		return agent
	}
	name := sha256.Sum256([]byte(agent))
	return "agent-" + hex.EncodeToString(name[:12])
}

type Client struct {
	endpoint string
	token    string
	http     *http.Client
}

type Capability struct {
	Account string `json:"account"`
	Speech  struct {
		Model      string `json:"model"`
		Stream     bool   `json:"stream"`
		Directions bool   `json:"directions"`
		Design     bool   `json:"design"`
	} `json:"speech"`
	Voices        []string             `json:"voices"`
	Transcription []TranscriptionModel `json:"transcription"`
	Wakeword      []TranscriptionModel `json:"wakeword"`
}

type TranscriptionModel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Available bool   `json:"available"`
}

type Speech struct {
	Input        string `json:"input"`
	Voice        string `json:"voice"`
	Lang         string `json:"lang,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Stream       bool   `json:"stream"`
}

func ServerAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.Fragment != "" || u.ForceQuery || (u.Path != "" && u.Path != "/") {
		return "", errors.New(i18n.T("voice_address_invalid", "Invalid FedVoice server address."))
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !validLANHost(u.Hostname())) {
		return "", privateHTTPError()
	}
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/"), nil
}

// UserServerAddress accepts a bare LAN address as HTTP on the default gateway port.
func UserServerAddress(value string) (string, error) {
	address, err := ServerAddress(value)
	if err != nil || strings.Contains(value, "://") {
		return address, err
	}
	u, _ := url.Parse(address)
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	ip, ipErr := netip.ParseAddr(host)
	if host != "fedvoice" && host != "fedvoice.local" && host != "localhost" &&
		(ipErr != nil || !ip.Unmap().IsPrivate() && !ip.IsLoopback()) {
		return address, nil
	}
	u.Scheme = "http"
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "8080")
	}
	return ServerAddress(u.String())
}

func privateHTTPError() error {
	return errors.New(i18n.T("voice_https_required", "Use HTTPS or an explicit HTTP address on the private LAN."))
}

func validLANHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return privateIP(ip)
	}
	return len(host) <= 253 && lanHostname.MatchString(host)
}

func privateIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback()
}

func lanAddresses(ctx context.Context, host string, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	if strings.EqualFold(host, "localhost") {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}, nil
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if privateIP(ip) {
			return []netip.Addr{ip}, nil
		}
		return nil, privateHTTPError()
	}
	addrs, err := lookup(ctx, "ip", host)
	private := privateAddresses(addrs)
	if (err != nil || len(private) == 0) && strings.EqualFold(strings.TrimSuffix(host, "."), "fedvoice") && ctx.Err() == nil {
		addrs, err = lookup(ctx, "ip", "fedvoice.local")
		private = privateAddresses(addrs)
	}
	if err != nil {
		return nil, err
	}
	if len(private) == 0 {
		return nil, privateHTTPError()
	}
	return private, nil
}

func privateAddresses(addrs []netip.Addr) []netip.Addr {
	private := make([]netip.Addr, 0, len(addrs))
	for _, ip := range addrs {
		if privateIP(ip) {
			private = append(private, ip)
		}
	}
	return private
}

func TokenKey(address string) string {
	sum := sha256.Sum256([]byte(address))
	return "fedvoice_key_" + hex.EncodeToString(sum[:16])
}

func NewClient(address, caPath, token string) (*Client, error) {
	address, err := ServerAddress(address)
	if err != nil {
		return nil, err
	}
	var cert []byte
	if caPath != "" && strings.HasPrefix(address, "https://") {
		cert, err = os.ReadFile(caPath)
		if err != nil {
			return nil, err
		}
	}
	return NewClientWithCA(address, cert, token)
}

// NewClientWithCA accepts a PEM trust root read by clients from a confined file.
func NewClientWithCA(address string, cert []byte, token string) (*Client, error) {
	address, err := ServerAddress(address)
	if err != nil {
		return nil, err
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(cert) != 0 {
		// A configured FedVoice certificate is the trust root for this client.
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(cert) {
			return nil, errors.New(i18n.T("voice_cert_invalid", "Invalid FedVoice certificate."))
		}
		tlsConfig.RootCAs = roots
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	dialContext := dialer.DialContext
	if strings.HasPrefix(address, "http://") {
		dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			addresses, err := lanAddresses(ctx, host, lookupVoiceLAN)
			if err != nil {
				return nil, err
			}
			for _, ip := range addresses {
				// Dial the checked literal, so a second DNS lookup cannot send a
				// LAN credential to a public address.
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				err = dialErr
			}
			return nil, err
		}
	}
	transport := &http.Transport{
		DialContext: dialContext, TLSClientConfig: tlsConfig,
		TLSHandshakeTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second,
	}
	return &Client{endpoint: address, token: token, http: &http.Client{
		Transport:     transport,
		Timeout:       6 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) request(ctx context.Context, method, path, mime string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, body)
	if err != nil {
		return nil, err
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		if path == guidedSpeechPath && resp.StatusCode == http.StatusNotFound {
			return nil, ErrGuidanceUnavailable
		}
		var problem struct{ Detail string }
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&problem); err != nil {
			problem.Detail = ""
		}
		return nil, HTTPError{Status: resp.StatusCode, Detail: problem.Detail}
	}
	return resp, nil
}

func (c *Client) Capabilities(ctx context.Context) (Capability, error) {
	var caps Capability
	resp, err := c.request(ctx, http.MethodGet, "/v1/capabilities", "", nil)
	if err != nil {
		return caps, err
	}
	defer resp.Body.Close()
	err = json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&caps)
	return caps, err
}

func (c *Client) Speak(ctx context.Context, speech Speech) error {
	return c.SpeakWithProgress(ctx, speech, nil)
}

// SpeakWithProgress calls onAudio when the WAV's first sample bytes are ready.
func (c *Client) SpeakWithProgress(ctx context.Context, speech Speech, onAudio func()) error {
	speech.Stream = true
	resp, err := c.speechResponse(ctx, speech)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if onAudio == nil {
		return Play(ctx, resp.Body)
	}
	return Play(ctx, &wavProgressReader{audio: bufio.NewReaderSize(resp.Body, 8192), onAudio: onAudio})
}

// Synthesize returns a complete WAV for clients with a native media player.
func (c *Client) Synthesize(ctx context.Context, speech Speech) ([]byte, error) {
	speech.Stream = false
	resp, err := c.speechResponse(ctx, speech)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const limit = 32 << 20
	audio, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && (len(audio) < 12 || len(audio) > limit || string(audio[8:12]) != "WAVE" ||
		(string(audio[:4]) != "RIFF" && string(audio[:4]) != "RF64")) {
		return nil, errors.New(i18n.T("voice_unexpected_audio", "FedVoice returned a non-WAV response."))
	}
	return audio, err
}

func (c *Client) speechResponse(ctx context.Context, speech Speech) (*http.Response, error) {
	data, err := json.Marshal(speech)
	if err != nil {
		return nil, err
	}
	path := "/v1/audio/speech"
	if speech.Instructions != "" {
		path = guidedSpeechPath
	}
	resp, err := c.request(ctx, http.MethodPost, path, "application/json", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if mime := resp.Header.Get("Content-Type"); !strings.HasPrefix(mime, "audio/wav") && !strings.HasPrefix(mime, "audio/x-wav") {
		resp.Body.Close()
		return nil, errors.New(i18n.T("voice_unexpected_audio", "FedVoice returned a non-WAV response."))
	}
	return resp, nil
}

type wavProgressReader struct {
	audio   *bufio.Reader
	onAudio func()
}

func (r *wavProgressReader) Read(p []byte) (int, error) {
	if r.onAudio != nil {
		onAudio := r.onAudio
		r.onAudio = nil
		if wavSamplesReady(r.audio) {
			onAudio()
		}
	}
	return r.audio.Read(p)
}

func wavSamplesReady(audio *bufio.Reader) bool {
	prefix, err := audio.Peek(12)
	if err != nil || string(prefix[8:12]) != "WAVE" ||
		(string(prefix[:4]) != "RIFF" && string(prefix[:4]) != "RF64") {
		return false
	}
	for offset := uint64(12); offset+9 <= uint64(audio.Size()); {
		chunk, err := audio.Peek(int(offset + 8))
		if err != nil {
			return false
		}
		if string(chunk[offset:offset+4]) == "data" {
			_, err := audio.Peek(int(offset + 9))
			return err == nil
		}
		size := uint64(binary.LittleEndian.Uint32(chunk[offset+4 : offset+8]))
		offset += 8 + size + size%2
	}
	return false
}

func Play(ctx context.Context, audio io.Reader) error {
	return play(ctx, audio, "wav")
}

func PlayMP3(ctx context.Context, audio io.Reader) error {
	return play(ctx, audio, "mp3")
}

func play(ctx context.Context, audio io.Reader, format string) error {
	var command *exec.Cmd
	if path, err := exec.LookPath("ffplay"); err == nil {
		command = exec.CommandContext(ctx, path, "-hide_banner", "-loglevel", "error", "-nodisp",
			"-autoexit", "-f", format, "-probesize", "32", "-analyzeduration", "0", "-i", "pipe:0")
	} else if path, err := exec.LookPath("mpv"); err == nil {
		command = exec.CommandContext(ctx, path, "--no-config", "--no-video", "--no-terminal", "--demuxer-lavf-format="+format, "-")
	} else {
		return playSystemAudio(ctx, audio, format)
	}
	command.Stdin = io.LimitReader(audio, 32<<20)
	return command.Run()
}

func readAudio(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New(i18n.T("voice_audio_limit", "The recording is too large or is not a regular file."))
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New(i18n.T("voice_audio_limit", "The recording is too large or is not a regular file."))
	}
	return data, err
}

func (c *Client) Upload(ctx context.Context, name, path string) error {
	data, err := readAudio(path, 2<<20)
	if err != nil {
		return err
	}
	resp, err := c.request(ctx, http.MethodPut, "/v1/voices/"+url.PathEscape(name), "audio/wav", bytes.NewReader(data))
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func (c *Client) Transcribe(ctx context.Context, model, language, path string) (string, error) {
	data, err := readAudio(path, audioLimit)
	if err != nil {
		return "", err
	}
	return c.transcribe(ctx, model, language, filepath.Base(path), data)
}

func (c *Client) TranscribeWAV(ctx context.Context, model string, wav []byte) (string, error) {
	return c.TranscribeWAVLanguage(ctx, model, "auto", wav)
}

func (c *Client) TranscribeWAVLanguage(ctx context.Context, model, language string, wav []byte) (string, error) {
	if language == "" {
		language = "auto"
	}
	return c.transcribe(ctx, model, language, "microphone.wav", wav)
}

func (c *Client) transcribe(ctx context.Context, model, language, name string, data []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", model); err != nil {
		return "", err
	}
	if err := form.WriteField("language", language); err != nil {
		return "", err
	}
	file, err := form.CreateFormFile("file", name)
	if err != nil {
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	resp, err := c.request(ctx, http.MethodPost, "/v1/audio/transcriptions", form.FormDataContentType(), &body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var result struct{ Text string }
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result)
	return result.Text, err
}
