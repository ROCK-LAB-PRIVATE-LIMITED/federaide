//go:build !386

package video

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-avkit/avkit/container"
	"github.com/go-avkit/decode"
)

const (
	Available  = true
	mediaLimit = 96 << 20
	maxLength  = 30 * time.Minute
	audioRate  = 16000
)

// PrepareWithProgress reports the amount of audio processed for the waterfall.
func PrepareWithProgress(ctx context.Context, source, cache string, count int, transcribe Transcriber, progress func(time.Duration)) (Result, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, 6*time.Minute)
	defer cancel()
	if err := os.MkdirAll(cache, 0700); err != nil {
		return Result{}, err
	}
	dir, err := os.MkdirTemp(cache, "video-")
	if err != nil {
		return Result{}, err
	}
	var result Result
	var mediaData []byte
	if IsURL(source) {
		var remoteErr error
		mediaData, result, remoteErr = fetchMedia(ctx, source, dir)
		result.MediaError = remoteErr
	} else {
		mediaData, err = readLocal(source)
		if err != nil {
			_ = os.RemoveAll(dir)
			return Result{}, err
		}
	}
	if len(mediaData) != 0 {
		reader, mediaErr := mediaReader(mediaData)
		if mediaErr == nil {
			videoTrack, audioTrack := false, false
			for _, track := range reader.File().Tracks {
				videoTrack = videoTrack || track.Kind == container.Video
				audioTrack = audioTrack || track.Kind == container.Audio
			}
			if videoTrack {
				result.Frames, mediaErr = sampleFrames(ctx, reader, dir, count)
			}
			if audioTrack {
				prepareAudioTrack(ctx, reader, dir, transcribe, progress, &result)
			} else {
				result.AudioError = ErrNoAudio
			}
		}
		result.MediaError = mediaErr
	}
	if result.Transcript != "" {
		result.TranscriptSource = "configured dictation provider"
	}
	if len(result.Frames) == 0 && result.Thumbnail == "" && result.Spectrum == "" {
		_ = os.RemoveAll(dir)
	}
	if parent.Err() != nil {
		_ = os.RemoveAll(dir)
		return Result{}, parent.Err()
	}
	if !result.YouTubePreview && len(result.Frames) == 0 && result.Thumbnail == "" && result.Spectrum == "" && result.Title == "" && result.Transcript == "" {
		if result.MediaError != nil {
			return Result{}, result.MediaError
		}
		if result.SpectrumError != nil {
			return Result{}, result.SpectrumError
		}
		if result.AudioError != nil {
			return Result{}, result.AudioError
		}
		return Result{}, errors.New("no readable frames or speech")
	}
	return result, nil
}

func readLocal(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("video source is not a regular file")
	}
	return readMedia(file, info.Size())
}

func readMedia(src io.Reader, size int64) ([]byte, error) {
	if size > mediaLimit {
		return nil, fmt.Errorf("video exceeds %d MiB", mediaLimit>>20)
	}
	data, err := io.ReadAll(io.LimitReader(src, mediaLimit+1))
	if len(data) > mediaLimit {
		return nil, fmt.Errorf("video exceeds %d MiB", mediaLimit>>20)
	}
	return data, err
}

func mediaReader(data []byte) (*container.Reader, error) {
	reader, err := container.NewReaderWithLimits(data, container.ReaderLimits{MaxTrackFrames: 260000, MaxFrames: 300000})
	if err != nil {
		return nil, err
	}
	if reader.File().DurationSeconds() > maxLength.Seconds() {
		return nil, fmt.Errorf("video exceeds %d minutes", int(maxLength.Minutes()))
	}
	return reader, nil
}

func findTrack(reader *container.Reader, id uint32) (container.Track, bool) {
	for _, track := range reader.File().Tracks {
		if track.ID == id {
			return track, true
		}
	}
	return container.Track{}, false
}

func sampleFrames(ctx context.Context, reader *container.Reader, dir string, count int) ([]Frame, error) {
	id, err := decode.FirstVideoTrack(reader)
	if err != nil {
		return nil, err
	}
	track, ok := findTrack(reader, id)
	if !ok || track.Timescale == 0 {
		return nil, errors.New("video timing is unavailable")
	}
	duration := track.DurationSeconds()
	if duration <= 0 {
		duration = reader.File().DurationSeconds()
	}
	if duration <= 0 {
		samples, err := reader.Samples(id)
		if err != nil {
			return nil, err
		}
		var end uint64
		for _, sample := range samples {
			end += uint64(sample.Duration)
		}
		duration = float64(end) / float64(track.Timescale)
	}
	if duration <= 0 || duration > maxLength.Seconds() {
		return nil, errors.New("video has unknown duration or exceeds 30 minutes")
	}
	count = min(max(count, 1), MaxFrames)
	target := func(i int) float64 { return (float64(i) + 0.5) * duration / float64(count) }
	var frames []Frame
	var previous *decode.Frame
	var previousTime, start float64
	save := func(picture *decode.Frame, seconds float64) error {
		img, err := frameImage(picture, 640)
		if err != nil {
			return err
		}
		path := filepath.Join(dir, fmt.Sprintf("frame-%02d.png", len(frames)+1))
		if err := savePNG(path, img); err != nil {
			return err
		}
		frames = append(frames, Frame{Path: path, Time: time.Duration(seconds * float64(time.Second))})
		return nil
	}
	for picture, err := range decode.Frames(reader, id, decode.Config{MaxFrameMBs: 33000, MaxSampleBytes: 12 << 20}) {
		if ctx.Err() != nil {
			return frames, ctx.Err()
		}
		if err != nil {
			return frames, err
		}
		if picture.Corrupt {
			continue
		}
		stamp := float64(picture.PTS) / float64(track.Timescale)
		if previous == nil {
			start = stamp
		}
		stamp -= start
		for len(frames) < count && stamp >= target(len(frames)) {
			frame, seconds := picture, stamp
			if previous != nil && target(len(frames))-previousTime < stamp-target(len(frames)) {
				frame, seconds = previous, previousTime
			}
			if err := save(frame, seconds); err != nil {
				return frames, err
			}
		}
		if len(frames) == count {
			return frames, nil
		}
		previous, previousTime = picture, stamp
	}
	for previous != nil && len(frames) < count {
		if err := save(previous, previousTime); err != nil {
			return frames, err
		}
	}
	if len(frames) == 0 {
		return nil, errors.New("no decodable video frames")
	}
	return frames, nil
}

func savePNG(path string, img image.Image) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	return errors.Join(enc.Encode(file, img), file.Close())
}

func frameImage(p *decode.Frame, maxSide int) (*image.YCbCr, error) {
	if p.Width <= 0 || p.Height <= 0 {
		return nil, errors.New("invalid video frame dimensions")
	}
	width, height := p.Width, p.Height
	if side := max(width, height); side > maxSide {
		width, height = max(1, width*maxSide/side), max(1, height*maxSide/side)
	}
	out := image.NewYCbCr(image.Rect(0, 0, width, height), image.YCbCrSubsampleRatio444)
	copyPlane := func(dst, src []byte, stride, w, h, depth int) error {
		if len(src) == 0 {
			for i := range dst {
				dst[i] = 128
			}
			return nil
		}
		size := 1
		if depth > 8 {
			size = 2
		}
		if depth < 8 || depth > 16 || w <= 0 || h <= 0 || stride < w*size || (h-1)*stride+w*size > len(src) {
			return errors.New("invalid video frame plane")
		}
		for y := range height {
			for x := range width {
				i := (y*h/height)*stride + (x*w/width)*size
				if size == 1 {
					dst[y*width+x] = src[i]
				} else {
					dst[y*width+x] = byte(binary.LittleEndian.Uint16(src[i:]) >> (depth - 8))
				}
			}
		}
		return nil
	}
	cw, ch := p.ChromaSize()
	return out, errors.Join(copyPlane(out.Y, p.Y, p.YStride, p.Width, p.Height, p.BitDepth),
		copyPlane(out.Cb, p.Cb, p.CStride, cw, ch, p.BitDepthC), copyPlane(out.Cr, p.Cr, p.CStride, cw, ch, p.BitDepthC))
}

func prepareAudioTrack(ctx context.Context, reader *container.Reader, dir string, transcribe Transcriber, progress func(time.Duration), result *Result) {
	waterfall := newAudioWaterfall()
	nextUpdate := time.Now().Add(time.Second)
	if progress != nil {
		progress(0)
	}
	result.SpectrumError = decodeAudioTrack(ctx, reader, func(sample int16) error {
		waterfall.add(sample)
		if progress != nil && waterfall.samples%audioRate == 0 && time.Now().After(nextUpdate) {
			progress(time.Duration(waterfall.samples) * time.Second / audioRate)
			nextUpdate = time.Now().Add(time.Second)
		}
		return nil
	})
	if result.SpectrumError == nil {
		path := filepath.Join(dir, "audio-waterfall.png")
		if err := savePNG(path, waterfall.image()); err != nil {
			_ = os.Remove(path)
			result.SpectrumError = err
		} else {
			result.Spectrum = path
		}
	}

	// Finish the PNG before optional provider I/O. Decode again for speech so
	// only one WAV chunk is held in memory and no intermediate audio is saved.
	if transcribe == nil {
		result.AudioError = ErrSTTOff
	} else {
		result.Transcript, result.AudioError = transcribeAudioTrack(ctx, reader, transcribe)
	}
}

func transcribeAudioTrack(ctx context.Context, reader *container.Reader, transcribe Transcriber) (string, error) {
	const chunkBytes = audioRate * 45 * 2
	pcm := make([]byte, 0, chunkBytes)
	var transcript strings.Builder
	var sentSamples int
	send := func() error {
		if len(pcm) == 0 {
			return nil
		}
		begin := time.Duration(sentSamples) * time.Second / audioRate
		text, err := transcribe(ctx, monoWAV(pcm, audioRate))
		if text = strings.TrimSpace(text); text != "" {
			fmt.Fprintf(&transcript, "%s %s\n", Timestamp(begin), text)
		}
		sentSamples += len(pcm) / 2
		pcm = pcm[:0]
		if err != nil {
			return fmt.Errorf("dictation provider at %s: %w", Timestamp(begin), err)
		}
		return nil
	}
	err := decodeAudioTrack(ctx, reader, func(sample int16) error {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(sample))
		if len(pcm) == chunkBytes {
			return send()
		}
		return nil
	})
	if err == nil {
		err = send()
	}
	if err == nil && transcript.Len() == 0 {
		err = ErrNoSpeech
	}
	return transcript.String(), err
}

func decodeAudioTrack(ctx context.Context, reader *container.Reader, emit func(int16) error) error {
	id, err := decode.FirstAudioTrack(reader)
	if err != nil {
		return err
	}
	config, err := reader.TrackConfig(id)
	if err != nil {
		return err
	}
	audio, err := decode.NewAudioTrack(config, decode.AudioConfig{})
	if err != nil {
		return err
	}
	defer audio.Close()
	samples, err := reader.Samples(id)
	if err != nil {
		return err
	}
	var phase, valueCount, inputRate, outputSamples int
	var sum float64
	appendAudio := func(buffers []decode.Audio) error {
		for _, buffer := range buffers {
			size := buffer.Format.Size()
			if size == 0 || buffer.Channels < 1 || buffer.Channels > 8 || buffer.SampleRate < 8000 || buffer.SampleRate > 192000 {
				return errors.New("unsupported decoded audio format")
			}
			if buffer.SampleRate != inputRate {
				phase, valueCount, sum, inputRate = 0, 0, 0, buffer.SampleRate
			}
			for i := range buffer.Samples() {
				var mixed float64
				for channel := range buffer.Channels {
					data := buffer.Data[(i*buffer.Channels+channel)*size:]
					switch buffer.Format {
					case decode.SampleS16:
						mixed += float64(int16(binary.LittleEndian.Uint16(data))) / 32768
					case decode.SampleS32:
						mixed += float64(int32(binary.LittleEndian.Uint32(data))) / 2147483648
					case decode.SampleF32:
						mixed += float64(math.Float32frombits(binary.LittleEndian.Uint32(data)))
					}
				}
				sum += mixed / float64(buffer.Channels)
				valueCount++
				phase += audioRate
				value := sum / float64(valueCount)
				if math.IsNaN(value) {
					value = 0
				}
				for phase >= inputRate {
					phase -= inputRate
					outputSamples++
					if outputSamples > int(maxLength.Seconds())*audioRate {
						return errors.New("audio exceeds 30 minutes")
					}
					sample := int16(min(32767, max(-32768, value*32768)))
					if outputSamples%audioRate == 0 && ctx.Err() != nil {
						return ctx.Err()
					}
					if err := emit(sample); err != nil {
						return err
					}
				}
				if phase < audioRate {
					sum, valueCount = 0, 0
				}
			}
		}
		return nil
	}
	for _, sample := range samples {
		if err := ctx.Err(); err != nil {
			return err
		}
		block, err := audio.DecodeSample(sample)
		if err != nil {
			return err
		}
		if err := appendAudio(block); err != nil {
			return err
		}
	}
	tail, err := audio.Flush()
	if err != nil {
		return err
	}
	if err := appendAudio(tail); err != nil {
		return err
	}
	if outputSamples == 0 {
		return ErrNoSamples
	}
	return ctx.Err()
}

func monoWAV(pcm []byte, rate uint32) []byte {
	wav := append(make([]byte, 0, 44+len(pcm)), "RIFF"...)
	wav = binary.LittleEndian.AppendUint32(wav, uint32(36+len(pcm)))
	wav = append(wav, "WAVEfmt "...)
	wav = binary.LittleEndian.AppendUint32(wav, 16)
	wav = binary.LittleEndian.AppendUint16(wav, 1)
	wav = binary.LittleEndian.AppendUint16(wav, 1)
	wav = binary.LittleEndian.AppendUint32(wav, rate)
	wav = binary.LittleEndian.AppendUint32(wav, rate*2)
	wav = binary.LittleEndian.AppendUint16(wav, 2)
	wav = binary.LittleEndian.AppendUint16(wav, 16)
	wav = append(wav, "data"...)
	wav = binary.LittleEndian.AppendUint32(wav, uint32(len(pcm)))
	return append(wav, pcm...)
}
