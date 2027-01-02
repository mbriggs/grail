package storage

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestPreview(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1800, 900))); err != nil {
		t.Fatal(err)
	}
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

func TestGIFFrameBounds(t *testing.T) {
	for _, bounds := range []image.Rectangle{
		image.Rect(0, 0, 2000, 0), image.Rect(0, 0, 0, 100), image.Rect(0, 0, 0, 0),
		image.Rect(1998, 95, 2000, 100), image.Rect(0, 0, 2000, 100),
	} {
		var buf bytes.Buffer
		frame := image.NewPaletted(bounds, color.Palette{color.Black, color.White})
		err := gif.EncodeAll(&buf, &gif.GIF{
			Config: image.Config{Width: 2000, Height: 100, ColorModel: frame.Palette},
			Image:  []*image.Paletted{frame}, Delay: []int{0},
		})
		if err != nil {
			t.Fatal(err)
		}
		img, err := DecodeImage(buf.Bytes())
		thumb := Thumbnail(buf.Bytes(), 1200, 800)
		if bounds.Empty() {
			if err == nil || img != nil || thumb != nil {
				t.Errorf("accepted empty GIF frame %v", bounds)
			}
		} else if err != nil || img.Bounds() != bounds || thumb == nil {
			t.Errorf("rejected GIF frame %v: %v", bounds, err)
		}
	}
}

func TestImageLimits(t *testing.T) {
	for _, tc := range []struct {
		model color.Model
		w, h  int
		valid bool
	}{
		{color.NRGBAModel, 4000, 4000, true}, {color.NRGBAModel, 4000, 4001, false},
		{color.GrayModel, 16384, 1, true}, {color.GrayModel, 16385, 1, false}, {color.GrayModel, 1, 16385, false},
		{color.NRGBA64Model, 2000, 4000, true}, {color.NRGBA64Model, 2000, 4001, false},
		{color.RGBA64Model, 4001, 2000, false}, {color.Gray16Model, 4001, 2000, false},
	} {
		if fits(image.Config{Width: tc.w, Height: tc.h}, pixelLimit(nil, tc.model, "png")) != tc.valid {
			t.Errorf("%dx%d expected valid=%v", tc.w, tc.h, tc.valid)
		}
	}
}

func FuzzPreview(f *testing.F) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA64(image.Rect(0, 0, 17, 9))); err != nil {
		f.Fatal(err)
	}
	f.Add(buf.Bytes())
	f.Add([]byte("GIF89a"))
	f.Add(animatedWebP(f))
	f.Add(phoneJPEG(f, binary.LittleEndian, 6))
	f.Add(camera(0xc0, 16, 16, 0x22, 3))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		// Exercise metadata even for mutations rejected by the JPEG decoder.
		orientation := jpegOrientation(data)
		if orientation < 1 || orientation > 8 {
			t.Fatal(orientation)
		}
		img, err := DecodeImage(data)
		raw := Thumbnail(data, 13, 7)
		if err != nil {
			if img != nil || raw != nil {
				t.Fatal("invalid input produced a preview")
			}
			return
		}
		b := img.Bounds()
		if b.Empty() || b.Dx() > 16384 || b.Dy() > 16384 || b.Dx()*b.Dy() > pixelLimit(data, img.ColorModel(), img.Format) {
			t.Fatal(b)
		}
		preview, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		p := preview.Bounds()
		w, h := b.Dx(), b.Dy()
		if orientation >= 5 {
			w, h = h, w
		}
		if p.Empty() || p.Dx() > min(w, 13) || p.Dy() > min(h, 7) {
			t.Fatal(b, p)
		}
	})
}

func TestThumbnailFit(t *testing.T) {
	for _, tc := range []struct{ w, h, width, height, x, y int }{
		{49, 20, 29, 29, 29, 12},
		{20, 49, 29, 29, 12, 29},
		{8, 3, 4, 5, 4, 2},
		{8, 5, 4, 5, 4, 3},
		{6, 1, 3, 3, 3, 1},
		{9, 5, 100, 100, 9, 5},
		{9, 5, 1, int(^uint(0) >> 1), 1, 1},
	} {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, tc.w, tc.h))); err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(Thumbnail(buf.Bytes(), tc.width, tc.height)))
		if err != nil || cfg.Width != tc.x || cfg.Height != tc.y {
			t.Errorf("%dx%d within %dx%d: got %dx%d, %v, want %dx%d", tc.w, tc.h, tc.width, tc.height, cfg.Width, cfg.Height, err, tc.x, tc.y)
		}
	}
}

func animatedWebP(t testing.TB) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/two.webp")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAnimatedWebP(t *testing.T) {
	data := animatedWebP(t)
	img, err := DecodeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 2, 2) || color.RGBAModel.Convert(img.At(0, 0)) != (color.RGBA{255, 0, 0, 255}) {
		t.Fatal("expected the red first frame")
	}
	// Many tiny frames consume decoder setup work even within the pixel cap.
	const firstFrame, nextFrame = 44, 92
	malformed := bytes.Clone(data)
	// Keep the ANMF and chunk lengths intact but invalidate the VP8L signature.
	malformed[nextFrame+8+16+8] = 0
	if _, err := DecodeImage(malformed); err == nil {
		t.Fatal("accepted corrupt second frame")
	}
	for _, n := range []uint32{512, 513} {
		b := append(bytes.Clone(data[:firstFrame]), bytes.Repeat(data[firstFrame:nextFrame], int(n))...)
		size := firstFrame - 8 + (nextFrame-firstFrame)*n
		binary.LittleEndian.PutUint32(b[4:], size)
		if _, err := DecodeImage(b); (err == nil) != (n == 512) {
			t.Errorf("%d frames: %v", n, err)
		}
	}
	for i := range data {
		if _, err := DecodeImage(data[:i]); err == nil {
			t.Errorf("accepted truncation at %d", i)
		}
	}
	for _, i := range []int{30, 44, 52, 58, 68, 76, 92, 100, 116} {
		b := bytes.Clone(data)
		b[i] ^= 1
		if _, err := DecodeImage(b); err == nil {
			t.Errorf("accepted bad chunk or dimensions at %d", i)
		}
	}
}

func TestAnimatedWebPAlpha(t *testing.T) {
	data, err := os.ReadFile("testdata/alpha.webp")
	if err != nil {
		t.Fatal(err)
	}
	img, err := DecodeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := img.At(0, 0).RGBA()
	if a>>8 != 128 || r <= g || r <= b {
		t.Fatal(r, g, b, a)
	}
}

func TestOddAnimation(t *testing.T) {
	testcases.Corpus(t, "testdata/odd.webp", 1024, func(t *testing.T, data []byte) {
		img, err := DecodeImage(data)
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != image.Rect(0, 0, 17, 9) {
			t.Fatal(img.Bounds())
		}
	})
}
