package storage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"slices"
	"testing"
)

// camera writes a gray picture in color, whose blocks take two bits each.
func camera(frame byte, width, height uint16, brightness, components byte) []byte {
	codes := make([]byte, 16)
	codes[0] = 1 // One code, of one bit.
	describe := binary.BigEndian.AppendUint16([]byte{8}, height)
	describe = append(binary.BigEndian.AppendUint16(describe, width), components)
	scan := []byte{components}
	blocks := int(brightness>>4) * int(brightness&15)
	for i := range components {
		factor := byte(0x11)
		if i == 0 {
			factor = brightness
		} else {
			blocks++
		}
		describe = append(describe, i+1, factor, 0)
		scan = append(scan, i+1, 0)
	}
	across, down := 8*int(brightness>>4), 8*int(brightness&15)
	units := ((int(width) + across - 1) / across) * ((int(height) + down - 1) / down)
	start := []byte{0xff, 0xd8}
	if components == 4 { // The decoder asks which four, and Adobe's marker says CMYK.
		start = append(start, segment(0xee, append([]byte("Adobe"), 0, 100, 0, 0, 0, 0, 0)...)...)
	}
	return slices.Concat(start,
		segment(0xdb, append([]byte{0}, bytes.Repeat([]byte{1}, 64)...)...),
		segment(frame, describe...),
		segment(0xc4, append(append([]byte{0}, codes...), 0)...),
		segment(0xc4, append(append([]byte{0x10}, codes...), 0)...),
		segment(0xda, append(scan, 0, 63, 0)...),
		make([]byte, (units*blocks*2+7)/8), []byte{0xff, 0xd9})
}

func TestCameraJPEG(t *testing.T) {
	plain := camera(0xc0, 32, 32, 0x22, 3)
	scan := bytes.Index(plain, []byte{0xff, 0xda})
	frame := bytes.Index(plain, []byte{0xff, 0xc0})
	insert := func(at int, more ...byte) []byte { return slices.Insert(slices.Clone(plain), at, more...) }
	withScan := insert(len(plain)-2, plain[scan:len(plain)-2]...)
	for name, tc := range map[string]struct {
		data          []byte
		camera, valid bool
	}{
		"half the color":              {plain, true, true},
		"half across":                 {camera(0xc0, 32, 32, 0x21, 3), true, true},
		"half down":                   {camera(0xc0, 32, 32, 0x12, 3), true, true},
		"markers in the metadata":     {insert(2, segment(0xe1, 0xff, 0xc2, 0xff, 0xda)...), true, true},
		"another picture after it":    {slices.Concat(plain, plain), true, true},
		"all the color":               {camera(0xc0, 32, 32, 0x11, 3), false, true},
		"four components":             {camera(0xc0, 32, 32, 0x11, 4), false, true},
		"gray":                        {camera(0xc0, 32, 32, 0x11, 1), false, true},
		"extended":                    {camera(0xc1, 32, 32, 0x22, 3), false, true},
		"a second scan":               {withScan, false, true},
		"stray bytes":                 {insert(scan, 1, 2, 3), false, true},
		"a progressive frame first":   {insert(frame, segment(0xc2, plain[frame+4:frame+19]...)...), false, false},
		"a progressive frame second":  {insert(scan, segment(0xc2, plain[frame+4:frame+19]...)...), false, false},
		"a second frame":              {insert(scan, plain[frame:frame+19]...), false, false},
		"a scan before the frame":     {slices.Concat(plain[:frame], plain[scan:]), false, false},
		"a segment below its minimum": {insert(2, 0xff, 0xe0, 0, 1), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := cameraJPEG(tc.data); got != tc.camera {
				t.Error("camera:", got)
			}
			if _, err := jpeg.Decode(bytes.NewReader(tc.data)); (err == nil) != tc.valid {
				t.Error("decoder:", err)
			}
		})
	}
	for n := range plain {
		if cameraJPEG(plain[:n]) {
			t.Fatalf("took a file that stops after %d bytes", n)
		}
	}
}

func TestLargeJPEG(t *testing.T) {
	source, err := DecodeImage(camera(0xc0, 8160, 6120, 0x22, 3))
	if err != nil {
		t.Fatal(err)
	}
	if got := source.Fit(800, 800).Bounds(); got != image.Rect(0, 0, 800, 600) {
		t.Fatal(got)
	}
	for name, data := range map[string][]byte{
		"more than a phone's":  camera(0xc0, 8193, 6144, 0x22, 3),
		"too wide":             camera(0xc0, 16385, 8, 0x22, 3),
		"progressive":          camera(0xc2, 8160, 6120, 0x22, 3),
		"with all the color":   camera(0xc0, 8160, 6120, 0x11, 3),
		"with four components": camera(0xc0, 8160, 6120, 0x11, 4),
	} {
		if img, err := DecodeImage(data); img != nil || !errors.Is(err, ErrImageTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
