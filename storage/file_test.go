package storage

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestPreview(t *testing.T) {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1800, 900)))
	thumb := Thumbnail(buf.Bytes(), 1200, 800)
	c, err := png.DecodeConfig(bytes.NewReader(thumb))
	if err != nil || c.Width != 1200 || c.Height != 600 {
		t.Fatal(c, err)
	}
	if Thumbnail(buf.Bytes()[:38], 1200, 800) != nil {
		t.Fatal("preview of truncated image")
	}
	if Filename("a\r\n/b\u202e.pdf") != "a---b-.pdf" {
		t.Fatal("unsafe filename")
	}
}
