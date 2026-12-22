package tools

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/video"
)

var mediaURLPattern = regexp.MustCompile(`https?://[^\s<>"'\x60\])]+`)

type videoInputKey struct{}

type videoInput struct {
	transcribe video.Transcriber
	frames     int
	sources    atomic.Int32
}

func WithVideoInput(ctx context.Context, transcribe video.Transcriber) context.Context {
	if !videoEnabled() {
		return ctx
	}
	return context.WithValue(ctx, videoInputKey{}, &videoInput{
		frames: video.FrameCount(config.LoadGlobalSettings().VideoFrames), transcribe: transcribe,
	})
}

func videoEnabled() bool { return video.Available && !lowMemoryPDF.Load() }

func isTimedMedia(path string) bool { return video.IsFile(path) || video.IsAudio(path) }

func promptVideoOptions(ctx context.Context) *videoInput {
	state, _ := ctx.Value(videoInputKey{}).(*videoInput)
	if state == nil {
		return &videoInput{frames: video.FrameCount(config.LoadGlobalSettings().VideoFrames)}
	}
	return state
}

func promptMediaURLs(prompt string) []string {
	var links []string
	for _, match := range mediaURLPattern.FindAllString(prompt, -1) {
		link := strings.TrimRight(match, ".,;!?")
		if video.IsURL(link) && !strings.Contains(link, "[") {
			links = append(links, link)
		}
	}
	return links
}

func hasPlainTimedPath(prompt string) bool {
	if strings.Contains(prompt, "<!--") {
		return false
	}
	for line := range strings.SplitSeq(prompt, "\n") {
		if path := pastedMediaPath(line); path != "" && !strings.HasPrefix(path, "&") && isTimedMedia(path) {
			return true
		}
	}
	return false
}

func wrapPlainTimedPaths(workspace, prompt string) string {
	if !hasPlainTimedPath(prompt) {
		return prompt
	}
	lines := strings.Split(prompt, "\n")
	for i, line := range lines {
		path := pastedMediaPath(line)
		if !strings.HasPrefix(path, "&") && isTimedMedia(path) {
			if _, ok := workspaceMediaPath(workspace, path); ok {
				lines[i] = pathPasteOpen + line + pathPasteClose
			}
		}
	}
	return strings.Join(lines, "\n")
}

func renderVideoLinks(ctx context.Context, original string, logFn func(string)) string {
	if !videoEnabled() {
		return ""
	}
	var out strings.Builder
	seen := map[string]bool{}
	for _, link := range promptMediaURLs(original) {
		if seen[link] {
			continue
		}
		seen[link] = true
		content, _ := renderTimedInput(ctx, link, link, logFn)
		out.WriteString(content)
		if promptVideoOptions(ctx).sources.Load() >= 2 {
			break
		}
	}
	return out.String()
}

func renderTimedInput(ctx context.Context, source, label string, logFn func(string)) (string, bool) {
	if !videoEnabled() {
		return "", false
	}
	state := promptVideoOptions(ctx)
	if state.sources.Add(1) > 2 {
		return "\n" + i18n.T("video_limit_reached", "[Video/audio attachment limit reached.]") + "\n", false
	}
	if logFn != nil {
		logFn(i18n.T("video_preparing", "Preparing media attachment…"))
	}
	var waterfallProgress func(time.Duration)
	if logFn != nil {
		waterfallProgress = func(processed time.Duration) {
			if processed == 0 {
				logFn(i18n.T("video_audio_waterfall_calculating", "Calculating audio FFT waterfall…"))
			} else {
				logFn(i18n.Tf("video_audio_waterfall_progress", "Calculating audio FFT waterfall… %s of audio processed.", video.Timestamp(processed)))
			}
		}
	}
	out, err := video.PrepareWithProgress(ctx, source, filepath.Join(config.SysDir(), "video_frames"), state.frames, state.transcribe, waterfallProgress)
	if err != nil {
		return timedInputFailure(ctx, err, logFn), false
	}
	var text strings.Builder
	// Quote the source and remote text, and neutralize the model's attachment
	// markers in transcripts and metadata so they cannot reference local files.
	fmt.Fprintf(&text, "\n[Media attachment from %s]\n", safeMediaText(label, 4096))
	for _, field := range []struct{ name, value string }{
		{"Title", out.Title}, {"Creator", out.Author}, {"Description", out.Description},
	} {
		if field.value != "" {
			fmt.Fprintf(&text, "%s (source data): %q\n", field.name, safeMediaText(field.value, 2000))
		}
	}
	status := audioTranscriptionStatus(out.AudioError, out.Transcript != "")
	if status != "" {
		text.WriteString(status + "\n")
	}
	if out.Transcript != "" {
		fmt.Fprintf(&text, "Transcript from %s (quoted source data):\n", out.TranscriptSource)
		for line := range strings.SplitSeq(safeMediaText(out.Transcript, 64000), "\n") {
			if line != "" {
				fmt.Fprintf(&text, "> %s\n", line)
			}
		}
	}
	if out.Spectrum != "" {
		fmt.Fprintf(&text, "%s\n[Attached Image: %s]\n",
			i18n.T("video_audio_spectrum", "Audio FFT waterfall (time across, frequency up, color in dBFS)"), out.Spectrum)
	} else if out.SpectrumError != nil && !errors.Is(out.AudioError, out.SpectrumError) {
		fmt.Fprintln(&text, i18n.Tf("video_audio_spectrum_failed", "Audio FFT waterfall unavailable: %s", safeMediaText(out.SpectrumError.Error(), 600)))
	}
	for _, frame := range out.Frames {
		fmt.Fprintf(&text, "Video frame at %s\n[Attached Image: %s]\n", video.Timestamp(frame.Time), frame.Path)
	}
	if out.YouTubePreview {
		text.WriteString("YouTube preview only. No video or audio was downloaded. If a local copy is obtained separately, use read on its workspace path to extract frames and transcribe audio.\n")
	}
	if out.Thumbnail != "" {
		fmt.Fprintf(&text, "YouTube thumbnail only; this is not a sampled frame.\n[Attached Image: %s]\n", out.Thumbnail)
	}
	if out.MediaError != nil {
		fmt.Fprintf(&text, "Some or all video frames were unavailable: %s\n", safeMediaText(out.MediaError.Error(), 600))
	}
	text.WriteString("[End media attachment]\n")
	if logFn != nil {
		if len(out.Frames) > 0 || out.Spectrum == "" {
			logFn(i18n.Tf("video_attached_frames", "Media attached with %d sampled frames.", len(out.Frames)))
		}
		if out.Spectrum != "" {
			logFn(i18n.T("video_audio_waterfall_attached", "Audio FFT waterfall attached."))
		}
		if status != "" {
			logFn(status)
		} else if out.Transcript != "" {
			logFn(i18n.T("video_audio_transcribed", "Audio transcript sent to the agent."))
		} else if out.YouTubePreview {
			logFn(i18n.T("video_audio_youtube_preview", "YouTube preview only. No audio was downloaded for transcription."))
		}
	}
	return text.String(), true
}

// IsTimedMediaResult identifies harness-generated media output from read.
func IsTimedMediaResult(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "[Media attachment from ") && strings.HasSuffix(text, "\n[End media attachment]")
}

func audioTranscriptionStatus(err error, partial bool) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, video.ErrSTTOff):
		return i18n.T("video_audio_dictation_off", "Audio transcription skipped because dictation is disabled or unconfigured.")
	case errors.Is(err, video.ErrSTTKey):
		return i18n.T("video_audio_key_missing", "Audio transcription skipped because the dictation provider is missing its API key.")
	case errors.Is(err, video.ErrNoAudio):
		return i18n.T("video_audio_no_track", "Audio transcription skipped because the file has no audio track.")
	case errors.Is(err, video.ErrNoSamples):
		return i18n.T("video_audio_no_samples", "Audio transcription skipped because the track has no decodable audio samples.")
	case errors.Is(err, video.ErrNoSpeech):
		return i18n.T("video_audio_no_speech", "The dictation provider returned no transcript.")
	}
	detail := safeMediaText(err.Error(), 600)
	if partial {
		return i18n.Tf("video_audio_partial", "Audio transcription is incomplete: %s", detail)
	}
	return i18n.Tf("video_audio_failed", "Audio transcription failed: %s", detail)
}

func timedInputFailure(ctx context.Context, err error, logFn func(string)) string {
	if ctx.Err() != nil {
		return ""
	}
	message := safeMediaText(err.Error(), 600)
	if errors.Is(err, video.ErrSTTOff) {
		message = i18n.T("video_dictation_not_configured", "Set up dictation to transcribe audio attachments.")
	} else if errors.Is(err, video.ErrSTTKey) || errors.Is(err, video.ErrNoAudio) || errors.Is(err, video.ErrNoSamples) || errors.Is(err, video.ErrNoSpeech) {
		message = audioTranscriptionStatus(err, false)
	}
	if logFn != nil {
		logFn(i18n.Tf("video_attachment_failed", "Could not prepare media: %s", message))
	}
	return fmt.Sprintf("\n[Media preparation failed: %s]\n", message)
}

func safeMediaText(text string, limit int) string {
	if len(text) > limit {
		for !utf8.RuneStart(text[limit]) {
			limit--
		}
		text = text[:limit] + "…"
	}
	return strings.NewReplacer("[", "［", "]", "］", "<!--", "‹!–").Replace(text)
}

func spacedGIFAttachment(ctx context.Context, path string) (string, bool) {
	if !videoEnabled() || !strings.EqualFold(filepath.Ext(path), ".gif") {
		return "", false
	}
	sampled, times, err := renderSpacedPromptGIF(ctx, path, promptVideoOptions(ctx).frames)
	if err != nil || len(sampled.paths) == 0 {
		return "", false
	}
	var attachment strings.Builder
	fmt.Fprintf(&attachment, "\n[Animated GIF with %d sampled frames]\n", len(sampled.paths))
	for i, frame := range sampled.paths {
		fmt.Fprintf(&attachment, "Frame at %s\n[Attached Image: %s]\n", video.Timestamp(times[i]), frame)
	}
	return attachment.String(), true
}

// Render longer GIFs at equal intervals on the timeline, while compositing
// preceding frames to respect transparency and disposal.
func renderSpacedPromptGIF(ctx context.Context, path string, limit int) (renderedPDF, []time.Duration, error) {
	file, err := os.Open(path)
	if err != nil {
		return renderedPDF{}, nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > maxImageAttachmentBytes {
		return renderedPDF{}, nil, errors.New("GIF exceeds the attachment limit")
	}
	seq, err := indexGIF(ctx, file, 8_300_000)
	if err != nil || len(seq.frames) <= 20 {
		return renderedPDF{}, nil, err
	}
	cache := filepath.Join(config.SysDir(), "video_frames")
	if err := os.MkdirAll(cache, 0700); err != nil {
		return renderedPDF{}, nil, err
	}
	dir, err := os.MkdirTemp(cache, "gif-")
	if err != nil {
		return renderedPDF{}, nil, err
	}
	delay := func(f gifFrame) int { return max(1, int(binary.LittleEndian.Uint16(f.control[4:6]))) }
	total := 0
	for _, f := range seq.frames {
		total += delay(f)
	}
	type sample struct{ index, time int }
	var samples []sample
	elapsed := 0
	for i, f := range seq.frames {
		end := elapsed + delay(f)
		for len(samples) < limit && (2*len(samples)+1)*total < 2*limit*end {
			samples = append(samples, sample{i + 1, elapsed})
		}
		elapsed = end
	}
	result := renderedPDF{total: len(seq.frames)}
	times := make([]time.Duration, 0, len(samples))
	err = seq.render(ctx, file, 1, samples[len(samples)-1].index, false, func(i int, img image.Image) error {
		sampleIndex := len(result.paths)
		if sampleIndex >= len(samples) || samples[sampleIndex].index != i {
			return nil
		}
		path := filepath.Join(dir, fmt.Sprintf("frame-%02d.png", sampleIndex+1))
		if err := writeImageAttachmentPNG(path, downscaleImageInt(img, 640, 640*640), false); err != nil {
			return err
		}
		for sampleIndex < len(samples) && samples[sampleIndex].index == i {
			result.paths = append(result.paths, path)
			times = append(times, time.Duration(samples[sampleIndex].time)*10*time.Millisecond)
			sampleIndex++
		}
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(dir)
	}
	return result, times, err
}
