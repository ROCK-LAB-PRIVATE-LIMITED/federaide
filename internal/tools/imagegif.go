package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"io"
	"os"
	"runtime"
)

type gifFrame struct {
	start, end int64
	control    [8]byte
}

type gifSequence struct {
	header []byte
	canvas image.Rectangle
	frames []gifFrame
}

// Index the compressed frame blocks without decoding or retaining all frames.
func indexGIF(ctx context.Context, file *os.File, maxPixels int64) (gifSequence, error) {
	var seq gifSequence
	r := bufio.NewReader(file)
	header := make([]byte, 13)
	if _, err := io.ReadFull(r, header); err != nil {
		return seq, err
	}
	if string(header[:6]) != "GIF87a" && string(header[:6]) != "GIF89a" {
		return seq, fmt.Errorf("invalid GIF header")
	}
	u16 := func(p []byte) int { return int(binary.LittleEndian.Uint16(p)) }
	width, height := u16(header[6:]), u16(header[8:])
	if err := checkAttachmentPixels(width, height, maxPixels); err != nil {
		return seq, err
	}
	seq.canvas = image.Rect(0, 0, width, height)
	seq.header = header
	if header[10]&0x80 != 0 {
		palette := make([]byte, gifPaletteBytes(header[10]))
		if _, err := io.ReadFull(r, palette); err != nil {
			return seq, err
		}
		seq.header = append(seq.header, palette...)
	}
	pos := int64(len(seq.header))
	readByte := func() (byte, error) {
		pos++
		return r.ReadByte()
	}
	skip := func(n int) error {
		pos += int64(n)
		_, err := r.Discard(n)
		return err
	}
	blocks := func() error {
		for {
			size, err := readByte()
			if err != nil || size == 0 {
				return err
			}
			if err := skip(int(size)); err != nil {
				return err
			}
		}
	}
	var control [8]byte
	for {
		if err := ctx.Err(); err != nil {
			return seq, err
		}
		start := pos
		tag, err := readByte()
		if err != nil {
			return seq, err
		}
		switch tag {
		case 0x21: // Extension.
			label, err := readByte()
			if err != nil {
				return seq, err
			}
			if label == 0xf9 {
				control = [8]byte{0x21, 0xf9}
				if _, err := io.ReadFull(r, control[2:]); err != nil {
					return seq, err
				}
				pos += 6
				if control[2] != 4 || control[7] != 0 {
					return seq, fmt.Errorf("invalid GIF frame control")
				}
			} else {
				if err := blocks(); err != nil {
					return seq, err
				}
				if label == 0x01 { // Plain text consumes a preceding GCE.
					control = [8]byte{}
				}
			}
		case 0x2c: // Image descriptor.
			var descriptor [9]byte
			if _, err := io.ReadFull(r, descriptor[:]); err != nil {
				return seq, err
			}
			pos += int64(len(descriptor))
			x, y, w, h := u16(descriptor[:]), u16(descriptor[2:]), u16(descriptor[4:]), u16(descriptor[6:])
			if w == 0 || h == 0 || x+w > width || y+h > height {
				return seq, fmt.Errorf("GIF frame lies outside its canvas")
			}
			if descriptor[8]&0x80 != 0 {
				if err := skip(gifPaletteBytes(descriptor[8])); err != nil {
					return seq, err
				}
			}
			if _, err := readByte(); err != nil { // LZW minimum code size.
				return seq, err
			}
			if err := blocks(); err != nil {
				return seq, err
			}
			if len(seq.frames) >= 10000 {
				return seq, fmt.Errorf("GIF exceeds 10000 frames")
			}
			seq.frames = append(seq.frames, gifFrame{start, pos, control})
			control = [8]byte{}
		case 0x3b: // Trailer.
			if len(seq.frames) == 0 {
				return seq, fmt.Errorf("GIF contains no frames")
			}
			return seq, nil
		default:
			return seq, fmt.Errorf("invalid GIF block 0x%02x", tag)
		}
	}
}

func gifPaletteBytes(flags byte) int {
	return 3 * (2 << (flags & 7))
}

func (seq gifSequence) render(ctx context.Context, file *os.File, first, last int, lowMem bool, emit func(int, image.Image) error) error {
	canvas := image.NewNRGBA(seq.canvas)
	var background color.Color = color.Transparent
	idx := int(seq.header[11])
	// A transparent animation should keep its background transparent.
	if len(seq.header) > 13+3*idx+2 && seq.frames[0].control[3]&1 == 0 {
		rgb := seq.header[13+3*idx:]
		background = color.NRGBA{R: rgb[0], G: rgb[1], B: rgb[2], A: 255}
		draw.Draw(canvas, seq.canvas, image.NewUniform(background), image.Point{}, draw.Src)
	}
	bg := image.NewUniform(background)

	for i, frame := range seq.frames[:last] {
		if err := ctx.Err(); err != nil {
			return err
		}
		control := frame.control[:]
		if control[0] == 0 {
			control = nil
		}
		data := io.NewSectionReader(file, frame.start, frame.end-frame.start)
		img, err := gif.Decode(io.MultiReader(bytes.NewReader(seq.header), bytes.NewReader(control), data, bytes.NewReader([]byte{0x3b})))
		if err != nil {
			return fmt.Errorf("decode GIF frame %d: %w", i+1, err)
		}
		rect := img.Bounds()
		disposal := (frame.control[3] >> 2) & 7
		var previous *image.NRGBA
		if disposal == gif.DisposalPrevious && i+1 < last {
			previous = image.NewNRGBA(rect)
			draw.Draw(previous, rect, canvas, rect.Min, draw.Src)
		}
		draw.Draw(canvas, rect, img, rect.Min, draw.Over)
		if i+1 >= first {
			if err := emit(i+1, canvas); err != nil {
				return err
			}
		}
		if previous != nil {
			draw.Draw(canvas, rect, previous, rect.Min, draw.Src)
		} else if disposal == gif.DisposalBackground {
			draw.Draw(canvas, rect, bg, image.Point{}, draw.Src)
		}
		if lowMem {
			// Keep preceding frames from accumulating when GC is disabled.
			runtime.GC()
			runtime.Gosched()
		}
	}
	return nil
}
