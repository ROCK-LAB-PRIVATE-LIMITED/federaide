package voxfederaide

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"runtime"
	"strings"

	"github.com/rock-lab/fedlite/internal/i18n"
)

func recordFFmpeg(ctx context.Context, device string, emit func([]byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := []string{"-f", "pulse", "-i", "default"}
	switch runtime.GOOS {
	case "windows":
		if device == "" || strings.EqualFold(device, "default") {
			result, _ := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-list_devices", "true",
				"-f", "dshow", "-i", "dummy").CombinedOutput()
			match := regexp.MustCompile(`"([^"\r\n]+)" \(audio\)`).FindSubmatch(result)
			if len(match) > 0 {
				device = string(match[1])
			}
		}
		input = []string{"-f", "dshow", "-i", "audio=" + device}
	case "darwin":
		if device == "" {
			device = ":0"
		}
		input = []string{"-f", "avfoundation", "-i", device}
	default:
		if strings.HasPrefix(device, "alsa:") {
			input = []string{"-f", "alsa", "-i", strings.TrimPrefix(device, "alsa:")}
		} else if device != "" {
			input[3] = device
		}
	}
	args := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, input...)
	args = append(args, "-ar", "16000", "-ac", "1", "-flush_packets", "1", "-f", "s16le", "pipe:1")
	command := exec.CommandContext(ctx, "ffmpeg", args...)
	out, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	if err := command.Start(); err != nil {
		return fmt.Errorf("%s: %w", i18n.T("voice_mic_error", "Microphone capture failed"), err)
	}
	frame := make([]byte, pcmFrame)
	for {
		count, readErr := io.ReadFull(out, frame)
		count -= count % 2
		if count > 0 {
			if err := emit(frame[:count]); err != nil {
				cancel()
				_ = command.Wait()
				return err
			}
		}
		if readErr != nil {
			break
		}
	}
	err = command.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %s", i18n.T("voice_mic_error", "Microphone capture failed"), strings.TrimSpace(diagnostics.String()))
	}
	return nil
}
