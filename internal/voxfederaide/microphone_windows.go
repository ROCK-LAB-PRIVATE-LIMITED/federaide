package voxfederaide

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/rock-lab/fedlite/internal/i18n"
	"golang.org/x/sys/windows"
)

var (
	winmm               = windows.NewLazySystemDLL("winmm.dll")
	waveInOpen          = winmm.NewProc("waveInOpen")
	waveInStart         = winmm.NewProc("waveInStart")
	waveInReset         = winmm.NewProc("waveInReset")
	waveInClose         = winmm.NewProc("waveInClose")
	waveInPrepareHeader = winmm.NewProc("waveInPrepareHeader")
	waveInUnprepare     = winmm.NewProc("waveInUnprepareHeader")
	waveInAddBuffer     = winmm.NewProc("waveInAddBuffer")
	waveInGetNumDevs    = winmm.NewProc("waveInGetNumDevs")
	waveInGetDevCaps    = winmm.NewProc("waveInGetDevCapsW")
	waveInGetErrorText  = winmm.NewProc("waveInGetErrorTextW")
)

type waveFormat struct {
	tag, channels    uint16
	rate, byteRate   uint32
	align, bits, ext uint16
}

type waveHeader struct {
	data             *byte
	length, recorded uint32
	user             uintptr
	flags, loops     uint32
	next, reserved   uintptr
}

type waveInputCaps struct {
	manufacturer, product uint16
	driverVersion         uint32
	name                  [32]uint16
	formats               uint32
	channels, reserved    uint16
}

func inputDevice(device string) (uintptr, error) {
	if device == "" || strings.EqualFold(device, "default") {
		return uintptr(^uint32(0)), nil // WAVE_MAPPER
	}
	count, _, _ := waveInGetNumDevs.Call()
	if id, err := strconv.ParseUint(device, 10, 32); err == nil && id < uint64(count) {
		return uintptr(id), nil
	}
	for id := uintptr(0); id < count; id++ {
		var caps waveInputCaps
		code, _, _ := waveInGetDevCaps.Call(id, uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps))
		if code == 0 && strings.EqualFold(windows.UTF16ToString(caps.name[:]), device) {
			return id, nil
		}
	}
	return 0, fmt.Errorf(i18n.T("voice_windows_mic_not_found", "Windows microphone %q was not found. Use /voice mic default or choose a Windows device index."), device)
}

func waveInputError(code uintptr) error {
	var message [256]uint16
	if result, _, _ := waveInGetErrorText.Call(code, uintptr(unsafe.Pointer(&message[0])), uintptr(len(message))); result == 0 {
		return fmt.Errorf("%s: %s", i18n.T("voice_mic_error", "Microphone capture failed"), windows.UTF16ToString(message[:]))
	}
	return fmt.Errorf(i18n.T("voice_windows_mic_code", "Windows microphone capture failed (error %d)."), code)
}

func Record(ctx context.Context, device string, emit func([]byte) error) error {
	sentAudio := false
	err := recordWindows(ctx, device, func(frame []byte) error {
		sentAudio = true
		return emit(frame)
	})
	if err == nil || sentAudio || ctx.Err() != nil {
		return err
	}
	// Keep existing DirectShow selectors working when Windows waveform input
	// cannot resolve one, such as a name longer than its 31-character field.
	if _, lookupErr := exec.LookPath("ffmpeg"); lookupErr == nil {
		return recordFFmpeg(ctx, device, emit)
	}
	return err
}

func recordWindows(ctx context.Context, device string, emit func([]byte) error) error {
	if ctx.Err() != nil {
		return nil
	}
	id, err := inputDevice(device)
	if err != nil {
		return err
	}
	format := waveFormat{tag: 1, channels: 1, rate: sampleRate, byteRate: sampleRate * 2, align: 2, bits: 16}
	var handle uintptr
	if code, _, _ := waveInOpen.Call(uintptr(unsafe.Pointer(&handle)), id, uintptr(unsafe.Pointer(&format)), 0, 0, 0); code != 0 {
		return waveInputError(code)
	}

	var headers [3]waveHeader
	var buffers [len(headers)][pcmFrame]byte
	var pin runtime.Pinner
	pin.Pin(&headers[0])
	pin.Pin(&buffers[0])
	prepared := 0
	defer func() {
		waveInReset.Call(handle)
		for i := range prepared {
			waveInUnprepare.Call(handle, uintptr(unsafe.Pointer(&headers[i])), unsafe.Sizeof(headers[i]))
		}
		waveInClose.Call(handle)
		pin.Unpin()
	}()
	for i := range headers {
		header := &headers[i]
		header.data, header.length = &buffers[i][0], pcmFrame
		if code, _, _ := waveInPrepareHeader.Call(handle, uintptr(unsafe.Pointer(header)), unsafe.Sizeof(*header)); code != 0 {
			return waveInputError(code)
		}
		prepared++
		if code, _, _ := waveInAddBuffer.Call(handle, uintptr(unsafe.Pointer(header)), unsafe.Sizeof(*header)); code != 0 {
			return waveInputError(code)
		}
	}
	if code, _, _ := waveInStart.Call(handle); code != 0 {
		return waveInputError(code)
	}

	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	next := 0
	for {
		select {
		case <-ctx.Done():
			// Release also ends push-to-talk. Preserve the final partial buffer.
			if code, _, _ := waveInReset.Call(handle); code != 0 {
				return waveInputError(code)
			}
			for range len(headers) {
				n := min(headers[next].recorded, pcmFrame) &^ 1
				if n > 0 {
					if err := emit(buffers[next][:n]); err != nil {
						return err
					}
				}
				next = (next + 1) % len(headers)
			}
			return nil
		case <-tick.C:
			for range len(headers) {
				header := &headers[next]
				if atomic.LoadUint32(&header.flags)&1 == 0 { // WHDR_DONE
					break
				}
				n := min(header.recorded, pcmFrame) &^ 1
				if n > 0 {
					if err := emit(buffers[next][:n]); err != nil {
						return err
					}
				}
				header.recorded = 0
				if code, _, _ := waveInAddBuffer.Call(handle, uintptr(unsafe.Pointer(header)), unsafe.Sizeof(*header)); code != 0 {
					return waveInputError(code)
				}
				next = (next + 1) % len(headers)
			}
		}
	}
}
