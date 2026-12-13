// Package storage prepares uploaded files for application-owned persistence.
package storage

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"strings"
	"unicode"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Filename is for display and Content-Disposition only. Never use it as a path.
func Filename(raw string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune("%$|:;/<>?*\"\\", r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(raw))
}

// DecodeImage limits pixel allocation before decoding the first frame.
func DecodeImage(data []byte) (image.Image, error) {
	const maxPixels = 16_000_000
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > maxPixels/c.Height {
		return nil, errors.New("invalid image dimensions")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// Thumbnail returns a re-encoded PNG or nil for a download-only file.
func Thumbnail(data []byte, width, height int) []byte {
	if width < 1 || height < 1 {
		return nil
	}
	img, err := DecodeImage(data)
	if err != nil {
		return nil
	}
	b := img.Bounds()
	scale := min(float64(width)/float64(b.Dx()), float64(height)/float64(b.Dy()))
	if scale < 1 {
		dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(b.Dx())*scale)), max(1, int(float64(b.Dy())*scale))))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		img = dst
	}
	var out bytes.Buffer
	if png.Encode(&out, img) != nil {
		return nil
	}
	return out.Bytes()
}
