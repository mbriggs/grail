package webp_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/webp"
	"github.com/mbriggs/grail/storage"
)

func TestThumbnail(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 64, 32))
	for p := range src.Bounds().Dx() {
		for y := range src.Bounds().Dy() {
			src.SetNRGBA(p, y, color.NRGBA{R: 255, A: byte((p / 16) * 85)})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	data, err := webp.Thumbnail(ctx, buf.Bytes(), 32, 32)
	if err != nil {
		t.Fatal(err)
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || format != "webp" || img.Bounds() != image.Rect(0, 0, 32, 16) {
		t.Fatal(format, err)
	}
	for i, want := range []uint32{0, 85, 170, 255} {
		r, g, b, a := img.At(4+8*i, 8).RGBA()
		if a>>8 != want || (want != 0 && (r <= g || r <= b)) {
			t.Fatal(i, r, g, b, a)
		}
	}
	for _, in := range [][]byte{data, buf.Bytes()} {
		preview := storage.Preview(in)
		if preview == nil {
			t.Fatal("missing preview")
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.Header.Set("Range", "bytes=1-5")
		preview(w, req)
		_, format, _ := image.DecodeConfig(bytes.NewReader(in))
		if w.Code != 206 || w.Header().Get("Content-Type") != "image/"+format || w.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(w.Body.Bytes(), in[1:6]) {
			t.Fatal(w)
		}
	}
	if storage.Preview([]byte("<svg/>")) != nil {
		t.Fatal("accepted SVG")
	}
	if b, err := webp.Thumbnail(ctx, []byte("bad"), 32, 32); err != nil || b != nil {
		t.Fatal(b, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if b, err := webp.Thumbnail(canceled, buf.Bytes(), 32, 32); !errors.Is(err, context.Canceled) || b != nil {
		t.Fatal(b, err)
	}
}
