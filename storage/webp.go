package storage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"

	"golang.org/x/image/webp"
)

var errAnimation = errors.New("invalid WebP animation")

// Each RIFF chunk has a little-endian length and one pad byte for odd sizes.
func webpChunk(data []byte) (string, []byte, []byte) {
	if len(data) < 8 {
		return "", nil, nil
	}
	n := uint64(binary.LittleEndian.Uint32(data[4:]))
	end := 8 + n + n%2
	if end > uint64(len(data)) {
		return "", nil, nil
	}
	return string(data[:4]), data[8 : 8+n], data[end:]
}

func webpAnimation(data []byte, canvas image.Config) (image.Image, error) {
	if uint64(binary.LittleEndian.Uint32(data[4:]))+8 != uint64(len(data)) {
		return nil, errAnimation
	}
	var first image.Image
	started := false
	budget := maxImagePixels
	frames := 0
	for rest := data[30:]; len(rest) > 0; {
		kind, payload, next := webpChunk(rest)
		rest = next
		switch kind {
		case "ICCP", "EXIF", "XMP ":
		case "ANIM":
			if started || len(payload) != 6 {
				return nil, errAnimation
			}
			started = true
		case "ANMF":
			frames++
			if !started || frames > 512 || len(payload) < 16 {
				return nil, errAnimation
			}
			frame, err := webpFrameDecode(payload, canvas, &budget, first == nil)
			if err != nil {
				return nil, err
			}
			if first == nil {
				first = frame
			}
		default:
			return nil, errAnimation
		}
	}
	if first == nil {
		return nil, errAnimation
	}
	return first, nil
}

func uint24(p []byte) int {
	return int(p[0]) | int(p[1])<<8 | int(p[2])<<16
}

// Wrap the frame as a still WebP. The decoder checks the compressed dimensions
// against VP8X before allocating, including for a separate alpha plane.
func webpFrame(frame []byte, canvas image.Config, budget *int) (image.Image, error) {
	return webpFrameDecode(frame, canvas, budget, true)
}

func webpFrameDecode(frame []byte, canvas image.Config, budget *int, decode bool) (image.Image, error) {
	x, y := 2*uint24(frame), 2*uint24(frame[3:])
	w, h := 1+uint24(frame[6:]), 1+uint24(frame[9:])
	if x+w > canvas.Width || y+h > canvas.Height || w*h > *budget {
		return nil, errAnimation
	}
	*budget -= w * h
	body := frame[16:]
	kind, _, tail := webpChunk(body)
	var header [30]byte
	copy(header[:], "RIFF....WEBPVP8X")
	header[16] = 10 // VP8X payload length
	if kind == "ALPH" {
		header[20] = 0x10
		kind, _, tail = webpChunk(tail)
	}
	if len(tail) != 0 || (kind != "VP8 " && kind != "VP8L") {
		return nil, errAnimation
	}
	copy(header[24:], frame[6:12])
	binary.LittleEndian.PutUint32(header[4:], uint32(len(body)+len(header)-8))
	reader := io.MultiReader(bytes.NewReader(header[:]), bytes.NewReader(body))
	if !decode {
		config, err := webp.DecodeConfig(reader)
		if err == nil && (config.Width != w || config.Height != h) {
			err = errAnimation
		}
		return nil, err
	}
	return webp.Decode(reader)
}
