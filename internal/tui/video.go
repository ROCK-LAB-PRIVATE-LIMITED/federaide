package tui

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"github.com/rock-lab/fedlite/internal/video"
)

func (m *Model) handleVideoCommand(args []string) tea.Cmd {
	if iphoneMode.Load() || !video.Available {
		return m.showToast(toastWarn, uiText("video_platform_unavailable"))
	}
	settings := config.LoadGlobalSettings()
	if len(args) > 0 {
		count, ok := video.ParseFrameCount(args[0])
		if !ok || len(args) != 1 {
			return m.showToast(toastInfo, fmt.Sprintf(uiText("video_frames_usage"), video.MaxFrames))
		}
		settings.VideoFrames = count
		if err := config.SaveGlobalSettings(settings); err != nil {
			return m.showToast(toastError, err.Error())
		}
	}
	return m.showToast(toastInfo, fmt.Sprintf(uiText("video_frames_current"), video.FrameCount(settings.VideoFrames)))
}

func videoDictation(keys *config.Keystore) func(team, agent string) video.Transcriber {
	return func(team, _ string) video.Transcriber {
		settings := sttSettings(config.LoadGlobalSettings())
		if !settings.VoxFederaideSTTEnabled {
			return nil
		}
		return func(ctx context.Context, wav []byte) (string, error) {
			if settings.VoiceSTTProvider == elevenlabs.Provider {
				return transcribeElevenLabs(ctx, settings, keys, team, wav)
			}
			client, err := openSTTClient(ctx, settings, keys)
			if err != nil {
				return "", err
			}
			defer client.Close()
			return client.TranscribeWAV(ctx, microphoneModel(settings), wav)
		}
	}
}
