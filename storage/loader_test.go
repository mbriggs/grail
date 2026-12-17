package storage

import (
	"bytes"
	"crypto/rand"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"sync/atomic"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func TestImageLoaders(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for _, tc := range []struct {
		name    string
		encode  func(io.Writer, image.Image) error
		allowed bool
	}{
		{"png", png.Encode, true},
		{"jpeg", func(w io.Writer, i image.Image) error { return jpeg.Encode(w, i, nil) }, true},
		{"gif", func(w io.Writer, i image.Image) error { return gif.Encode(w, i, nil) }, true},
		{"bmp", bmp.Encode, false},
		{"tiff", func(w io.Writer, i image.Image) error { return tiff.Encode(w, i, nil) }, false},
	} {
		var buf bytes.Buffer
		if err := tc.encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		got, err := DecodeImage(buf.Bytes())
		if tc.allowed {
			if err != nil || got.Format != tc.name {
				t.Errorf("%s: %v, %v", tc.name, got, err)
			}
		} else if err == nil {
			t.Errorf("decoded %s through the global registry", tc.name)
		}
	}
}

// Even asking an unrelated codec for dimensions invokes application code.
func TestImageLoaderIsolation(t *testing.T) {
	var called atomic.Bool
	signature := "grail-foreign-loader" + rand.Text()
	image.RegisterFormat("foreign", signature, func(io.Reader) (image.Image, error) {
		called.Store(true)
		return nil, image.ErrFormat
	}, func(io.Reader) (image.Config, error) {
		called.Store(true)
		return image.Config{}, image.ErrFormat
	})
	data := []byte(signature)
	if _, err := DecodeImage(data); err == nil || Preview(data) != nil || called.Load() {
		t.Fatal("foreign decoder reached")
	}
}
