//go:build !windows

package voxfederaide

import (
	"context"
	"errors"
	"io"

	"github.com/rock-lab/fedlite/internal/i18n"
)

func playSystemAudio(_ context.Context, _ io.Reader, _ string) error {
	return errors.New(i18n.T("voice_player_needed", "Install ffplay or mpv to play voice audio."))
}
