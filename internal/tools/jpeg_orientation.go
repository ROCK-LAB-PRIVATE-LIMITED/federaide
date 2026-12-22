package tools

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"io"
)

// Read EXIF before the JPEG scan data. Invalid metadata leaves the image as encoded.
func jpegOrientation(src io.ReadSeeker) uint16 {
	if _, err := src.Seek(2, io.SeekStart); err != nil {
		return 1
	}
	var marker [1]byte
	var length [2]byte
	for {
		if _, err := io.ReadFull(src, marker[:]); err != nil || marker[0] != 0xff {
			return 1
		}
		for marker[0] == 0xff { // JPEG permits fill bytes before markers.
			if _, err := io.ReadFull(src, marker[:]); err != nil {
				return 1
			}
		}
		if marker[0] == 0xda || marker[0] == 0xd9 {
			return 1
		}
		if _, err := io.ReadFull(src, length[:]); err != nil {
			return 1
		}
		size := int(binary.BigEndian.Uint16(length[:])) - len(length)
		if size < 0 {
			return 1
		}
		if marker[0] == 0xe1 {
			var prefix [6]byte
			if size >= len(prefix) {
				if _, err := io.ReadFull(src, prefix[:]); err != nil {
					return 1
				}
				size -= len(prefix)
				if bytes.Equal(prefix[:], []byte("Exif\x00\x00")) {
					metadata := make([]byte, size)
					if _, err := io.ReadFull(src, metadata); err != nil {
						return 1
					}
					return exifOrientation(metadata)
				}
			}
		}
		if _, err := src.Seek(int64(size), io.SeekCurrent); err != nil {
			return 1
		}
	}
}

func exifOrientation(tiff []byte) uint16 {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := order.Uint32(tiff[4:8])
	if order.Uint16(tiff[2:4]) != 42 || offset < 8 || offset > uint32(len(tiff)-2) {
		return 1
	}
	count := int(order.Uint16(tiff[offset:]))
	entries := tiff[offset+2:]
	for range min(count, len(entries)/12) {
		entry := entries[:12]
		entries = entries[12:]
		if order.Uint16(entry) == 0x0112 && order.Uint16(entry[2:]) == 3 && order.Uint32(entry[4:]) == 1 {
			if value := order.Uint16(entry[8:]); value >= 1 && value <= 8 {
				return value
			}
		}
	}
	return 1
}

// Use a view over the downscaled image to avoid another full pixel buffer.
type orientedJPEG struct {
	image.Image
	orientation uint16
}

func (img orientedJPEG) Bounds() image.Rectangle {
	size := img.Image.Bounds().Size()
	if img.orientation >= 5 {
		size.X, size.Y = size.Y, size.X
	}
	return image.Rectangle{Max: size}
}

func (img orientedJPEG) At(x, y int) color.Color {
	bounds := img.Image.Bounds()
	if img.orientation >= 5 {
		x, y = y, x
	}
	switch img.orientation {
	case 2, 3, 7, 8:
		x = bounds.Dx() - 1 - x
	}
	switch img.orientation {
	case 3, 4, 6, 7:
		y = bounds.Dy() - 1 - y
	}
	return img.Image.At(x+bounds.Min.X, y+bounds.Min.Y)
}
