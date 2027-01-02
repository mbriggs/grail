// Package storage prepares uploaded files for application-owned persistence.
package storage

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"
	"unicode"

	"github.com/mbriggs/grail/storage/internal/dimensions"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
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

// An image's largest number of pixels, and of pixels on a side.
const (
	maxImagePixels = 16_000_000
	maxImageAxis   = 1 << 14
)

// ErrImageTooLarge indicates an image with more pixels than [DecodeImage] opens.
var ErrImageTooLarge = errors.New("storage: image too large")

// Image holds the original pixels and detected format of a bounded upload.
// Treat it as read-only while creating variants.
type Image struct {
	image.Image
	Format      string
	orientation int
}

type imageLoader struct {
	config func(io.Reader) (image.Config, error)
	decode func(io.Reader) (image.Image, error)
	format string
}

// Avoid image.DecodeConfig and image.Decode. An unrelated import can
// register a new parser for untrusted bytes, even for an existing format.
func loader(data []byte) imageLoader {
	switch http.DetectContentType(data) {
	case "image/png":
		return imageLoader{png.DecodeConfig, png.Decode, "png"}
	case "image/jpeg":
		return imageLoader{jpeg.DecodeConfig, jpeg.Decode, "jpeg"}
	case "image/gif":
		return imageLoader{gif.DecodeConfig, gif.Decode, "gif"}
	case "image/webp":
		return imageLoader{webp.DecodeConfig, webp.Decode, "webp"}
	}
	return imageLoader{}
}

// DecodeImage supports PNG, JPEG, GIF and WebP regardless of other codecs
// registered with image.RegisterFormat.
// It returns the first frame of GIF and animated WebP images.
// For animated WebP it decodes up to 512 frames with a combined 16 million pixels, to
// check them all.
// A JPEG can have up to 100 scans, since each can take as long as a whole picture.
// DecodeImage preserves stored pixel order. Thumbnail applies JPEG orientation.
// DecodeImage accepts up to 16 million pixels and 16,384 per axis, and otherwise returns
// [ErrImageTooLarge]. A 16-bit PNG may use eight bytes per pixel, so it gets half as many.
// A JPEG as cameras write it, baseline and in one scan, can have 50 million (8192 by 6144).
// These limits do not include decoder scratch space or concurrent requests.
func DecodeImage(data []byte) (*Image, error) {
	decoder := loader(data)
	if decoder.config == nil {
		return nil, image.ErrFormat
	}
	format := decoder.format
	c, err := decoder.config(bytes.NewReader(data))
	if err != nil || min(c.Width, c.Height) < 1 {
		return nil, errors.New("invalid image dimensions")
	}
	if limit := pixelLimit(data, c.ColorModel, format); !fits(c, limit) {
		return nil, fmt.Errorf("%w: %d by %d pixels, above %d in all or %d on a side", ErrImageTooLarge, c.Width, c.Height, limit, maxImageAxis)
	}
	if format == "jpeg" && !fewScans(data) {
		return nil, errors.New("invalid JPEG structure, or too many scans")
	}
	var img image.Image
	if format == "webp" && len(data) >= 30 && string(data[12:16]) == "VP8X" && data[20]&2 != 0 {
		img, err = webpAnimation(data, c)
	} else {
		img, err = decoder.decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, err
	}
	// GIF config describes the canvas. Its first frame may be smaller.
	if b := img.Bounds(); b.Empty() || b.Dx() > c.Width || b.Dy() > c.Height {
		return nil, errors.New("invalid image frame")
	}
	return &Image{Image: img, Format: format, orientation: jpegOrientation(data)}, nil
}

// pixelLimit returns how many pixels an image can have, by what they cost to decode.
func pixelLimit(data []byte, model color.Model, format string) int {
	switch {
	case format == "jpeg" && cameraJPEG(data):
		return maxCameraPixels
	case format == "png" && (model == color.RGBA64Model || model == color.NRGBA64Model || model == color.Gray16Model):
		// A transparency chunk can expand even 16-bit grayscale into NRGBA64.
		return maxImagePixels / 2
	}
	return maxImagePixels
}

func fits(c image.Config, pixels int) bool {
	return c.Width <= maxImageAxis && c.Height <= maxImageAxis && c.Width*c.Height <= pixels
}

// Thumbnail applies JPEG Exif orientation before fitting the bounds.
// It returns a re-encoded PNG or nil for a download-only file.
func Thumbnail(data []byte, width, height int) []byte {
	return encodePNG(Fit(data, width, height))
}

// Fit decodes an upload and returns oriented pixels for a custom encoder.
func Fit(data []byte, width, height int) image.Image {
	if width < 1 || height < 1 {
		return nil
	}
	source, err := DecodeImage(data)
	if err != nil {
		return nil
	}
	return source.Fit(width, height)
}

// Thumbnail encodes a PNG directly from the original pixels at each size.
func (source *Image) Thumbnail(width, height int) []byte {
	return encodePNG(source.Fit(width, height))
}

func encodePNG(img image.Image) []byte {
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
func (source *Image) Fit(width, height int) image.Image {
	if source == nil || source.Image == nil || width < 1 || height < 1 {
		return nil
	}
	img := source.Image
	b := img.Bounds()
	if b.Empty() {
		return nil
	}
	orientation := source.orientation
	w, h := b.Dx(), b.Dy()
	if orientation >= 5 {
		w, h = h, w
	}
	width, height = dimensions.Fit(w, h, width, height)
	if orientation > 1 {
		img = orientedThumbnail(img, orientation, width, height)
	} else if width < w || height < h {
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		img = dst
	}
	return img
}
