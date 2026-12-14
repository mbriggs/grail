// Package storage prepares uploaded files for application-owned persistence.
package storage

import (
	"bytes"
	"errors"
	"image"
	"image/color"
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

// DecodeImage accepts up to 16 million pixels and 16,384 per axis.
// A 16-bit PNG may use eight bytes per pixel, so allow half as many.
// These limits do not include decoder scratch space or concurrent requests.
func DecodeImage(data []byte) (image.Image, error) {
	c, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !validDimensions(c, format) {
		return nil, errors.New("invalid image dimensions")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	// GIF config describes the canvas. Its first frame may be smaller.
	if b := img.Bounds(); b.Empty() || b.Dx() > c.Width || b.Dy() > c.Height {
		return nil, errors.New("invalid image frame")
	}
	return img, nil
}

func validDimensions(c image.Config, format string) bool {
	const maxAxis = 1 << 14
	if c.Width < 1 || c.Height < 1 || c.Width > maxAxis || c.Height > maxAxis {
		return false
	}
	pixels := 16_000_000
	if format == "png" {
		// A transparency chunk can expand even 16-bit grayscale into NRGBA64.
		switch c.ColorModel {
		case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
			pixels /= 2
		}
	}
	return c.Width*c.Height <= pixels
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
