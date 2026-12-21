// Package video prepares video attachments for a chat.
package video

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultFrames = 10
	MaxFrames     = 20
)

var (
	ErrUnavailable = errors.New("video attachments are unavailable on this platform")
	ErrSTTOff      = errors.New("dictation is not configured")
	ErrSTTKey      = errors.New("the dictation provider is missing its API key")
	ErrNoAudio     = errors.New("the file has no audio track")
	ErrNoSamples   = errors.New("the audio track has no decodable samples")
	ErrNoSpeech    = errors.New("the dictation provider returned no text")
	youtubeID      = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
)

type Transcriber func(context.Context, []byte) (string, error)

type Frame struct {
	Path string
	Time time.Duration
}

type Result struct {
	Title, Author, Description, Transcript string
	TranscriptSource                       string
	YouTubePreview                         bool
	Frames                                 []Frame
	Thumbnail, Spectrum                    string
	AudioError, MediaError                 error
	SpectrumError                          error
}

func Prepare(ctx context.Context, source, cache string, count int, transcribe Transcriber) (Result, error) {
	return PrepareWithProgress(ctx, source, cache, count, transcribe, nil)
}

func IsFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi", ".ts", ".mpegts":
		return true
	}
	return false
}

func IsAudio(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".wav", ".wave", ".mp3", ".flac", ".aac", ".adts", ".m4a", ".opus", ".ogg", ".oga":
		return true
	}
	return false
}

func IsURL(source string) bool {
	parsed, err := url.Parse(source)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") &&
		parsed.Hostname() != "" && parsed.User == nil && (youtubeVideoID(parsed) != "" ||
		!isYouTubeStreamHost(parsed.Hostname()) && (IsFile(parsed.Path) || IsAudio(parsed.Path)))
}

func isYouTubeStreamHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "googlevideo.com" || strings.HasSuffix(host, ".googlevideo.com")
}

func youtubeVideoID(u *url.URL) string {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	var id string
	switch host {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "www.youtube-nocookie.com":
		if u.Path == "/watch" {
			id = u.Query().Get("v")
		} else if prefix, name, found := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/"); found &&
			(prefix == "shorts" || prefix == "live" || prefix == "embed") {
			id = name
		}
	case "youtu.be", "www.youtu.be":
		id = strings.TrimPrefix(u.Path, "/")
	}
	if youtubeID.MatchString(id) {
		return id
	}
	return ""
}

func FrameCount(stored int) int {
	if stored < 1 || stored > MaxFrames {
		return DefaultFrames
	}
	return stored
}

func ParseFrameCount(arg string) (int, bool) {
	if strings.EqualFold(arg, "default") {
		return DefaultFrames, true
	}
	n, err := strconv.Atoi(arg)
	return n, err == nil && n >= 1 && n <= MaxFrames
}

func Timestamp(d time.Duration) string {
	ms := d.Milliseconds()
	return fmt.Sprintf("%02d:%02d.%03d", ms/60000, ms/1000%60, ms%1000)
}
