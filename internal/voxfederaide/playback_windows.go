package voxfederaide

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/rock-lab/fedlite/internal/i18n"
	"golang.org/x/sys/windows"
)

var (
	mciSendString = winmm.NewProc("mciSendStringW")
	mciErrorText  = winmm.NewProc("mciGetErrorStringW")
	playbackID    atomic.Uint64
)

func playSystemAudio(ctx context.Context, audio io.Reader, format string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp("", "fedlite-voice-*."+format)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, copyErr := io.Copy(file, io.LimitReader(audio, 32<<20))
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Keep all commands for this device on the task that opened it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	alias := "fedliteVoice" + strconv.FormatUint(playbackID.Add(1), 10)
	if _, err := mciCommand(`open "` + file.Name() + `" alias ` + alias); err != nil {
		return err
	}
	defer mciCommand("close " + alias)
	if _, err := mciCommand("play " + alias); err != nil {
		return err
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			mode, err := mciCommand("status " + alias + " mode")
			if err != nil || mode != "playing" && mode != "seeking" {
				return err
			}
		}
	}
}

func mciCommand(command string) (string, error) {
	input, err := windows.UTF16PtrFromString(command)
	if err != nil {
		return "", err
	}
	var result [256]uint16
	code, _, _ := mciSendString.Call(uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(&result[0])), uintptr(len(result)), 0)
	if code == 0 {
		return windows.UTF16ToString(result[:]), nil
	}
	if ok, _, _ := mciErrorText.Call(code, uintptr(unsafe.Pointer(&result[0])), uintptr(len(result))); ok != 0 {
		return "", fmt.Errorf(i18n.T("voice_windows_playback_error", "Windows audio playback failed: %s"), windows.UTF16ToString(result[:]))
	}
	return "", fmt.Errorf(i18n.T("voice_windows_playback_code", "Windows audio playback failed (error %d)."), code)
}
