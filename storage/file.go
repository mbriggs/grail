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

const maxImagePixels = 16_000_000

// DecodeImage returns the first frame of GIF and animated WebP images.
// For WebP it checks up to 512 frames with a combined 16 million pixels.
// DecodeImage preserves stored pixel order. Thumbnail applies JPEG orientation.
// DecodeImage accepts up to 16 million pixels and 16,384 per axis.
// A 16-bit PNG may use eight bytes per pixel, so allow half as many.
// These limits do not include decoder scratch space or concurrent requests.
func DecodeImage(data []byte) (image.Image, error) {
	c, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !validDimensions(c, format) {
		return nil, errors.New("invalid image dimensions")
	}
	if format == "webp" && len(data) >= 30 && string(data[12:16]) == "VP8X" && data[20]&2 != 0 {
		return webpAnimation(data, c)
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
	pixels := maxImagePixels
	if format == "png" {
		// A transparency chunk can expand even 16-bit grayscale into NRGBA64.
		switch c.ColorModel {
		case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
			pixels /= 2
		}
	}
	return c.Width*c.Height <= pixels
}

// Thumbnail applies JPEG Exif orientation before fitting the bounds.
// It returns a re-encoded PNG or nil for a download-only file.
func Thumbnail(data []byte, width, height int) []byte {
	img := Fit(data, width, height)
	if img == nil {
		return nil
	}
	var out bytes.Buffer
	if png.Encode(&out, img) != nil {
		return nil
	}
	return out.Bytes()
}

// Fit returns the oriented pixels of a thumbnail for a custom encoder.
// It preserves aspect ratio, never enlarges and returns nil on invalid input.
func Fit(data []byte, width, height int) image.Image {
	if width < 1 || height < 1 {
		return nil
	}
	img, err := DecodeImage(data)
	if err != nil {
		return nil
	}
	b := img.Bounds()
	orientation := jpegOrientation(data)
	w, h := b.Dx(), b.Dy()
	if orientation >= 5 {
		w, h = h, w
	}
	// Clamp to decoded dimensions first so products fit even a 32-bit int.
	width, height = min(w, width), min(h, height)
	if width*h <= height*w {
		height = max(1, (width*h+w/2)/w)
	} else {
		width = max(1, (height*w+h/2)/h)
	}
	if orientation != 1 {
		img = orientedThumbnail(img, orientation, width, height)
	} else if width < w || height < h {
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		img = dst
	}
	return img
}
