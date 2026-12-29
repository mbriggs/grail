package storage

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"slices"
	"strings"
	"testing"
)

func segment(marker byte, body ...byte) []byte {
	size := uint16(len(body) + 2) //nolint:gosec // The tests write short segments.
	return append(binary.BigEndian.AppendUint16([]byte{0xff, marker}, size), body...)
}

// progressive is a gray picture of 8 by 8 pixels. Each extra scan has one end-of-band
// code for its only block.
func progressive(scans int) []byte {
	codes := make([]byte, 16)
	codes[0] = 1 // One code, of one bit.
	data := slices.Concat([]byte{0xff, 0xd8},
		segment(0xdb, append([]byte{0}, bytes.Repeat([]byte{1}, 64)...)...),
		segment(0xc2, 8, 0, 8, 0, 8, 1, 1, 0x11, 0),
		segment(0xc4, append(append([]byte{0}, codes...), 0)...),
		segment(0xc4, append(append([]byte{0x10}, codes...), 0)...),
		segment(0xda, 1, 1, 0, 0, 0, 0), []byte{0x7f})
	for range scans - 1 {
		data = slices.Concat(data, segment(0xda, 1, 1, 0, 1, 63, 0), []byte{0x7f})
	}
	return append(data, 0xff, 0xd9)
}

func TestJPEGScans(t *testing.T) {
	few, most, many := progressive(3), progressive(maxScans), progressive(maxScans+1)
	at := bytes.Index(many, []byte{0xff, 0xda})
	insert := func(data []byte, at int, more ...byte) []byte { return slices.Insert(slices.Clone(data), at, more...) }
	noise := bytes.Repeat([]byte{0xff, 0xda}, 2*maxScans)
	for name, tc := range map[string]struct {
		data []byte
		want bool
	}{
		"a few":                     {few, true},
		"the most":                  {most, true},
		"one more":                  {many, false},
		"stray bytes, few scans":    {insert(few, at, 1, 2, 3), true},
		"stray bytes, many scans":   {insert(many, at, 1, 2, 3), false},
		"padding before a marker":   {insert(many, at, 0xff, 0xff), false},
		"an escaped byte in a scan": {insert(many, len(many)-2, 0xff, 0), false},
		"restarts between scans":    {insert(many, len(many)-2, 0xff, 0xd0, 0xff, 0xd7), false},
		"padding before a restart":  {slices.Concat(few[:2], segment(0xe1, noise...), few[2:len(few)-2], []byte{0xff, 0xff, 0xd0, 0x7f, 0xff, 0xd9}), true},
		"markers in the metadata":   {insert(few, 2, segment(0xe1, noise...)...), true},
		"markers after the picture": {append(slices.Clone(few), noise...), true},
		"scans behind metadata":     {insert(many, 2, segment(0xe1, noise...)...), false},
		"scans behind a false end":  {insert(many, 2, segment(0xe1, 0xff, 0xd9)...), false},
	} {
		t.Run(name, func(t *testing.T) {
			// The decoder takes them all, so the limit is what refuses one.
			if _, err := jpeg.Decode(bytes.NewReader(tc.data)); err != nil {
				t.Fatal(err)
			}
			img, err := DecodeImage(tc.data)
			if (err == nil) != tc.want {
				t.Fatalf("decoded: %v, %v", img != nil, err)
			}
			if err != nil && !strings.Contains(err.Error(), "too many scans") {
				t.Fatal(err)
			}
		})
	}
}

// A file that is cut off or damaged is never taken for one with few scans by mistake.
func TestJPEGScansDamaged(t *testing.T) {
	many := progressive(3 * maxScans)
	for n := range len(many) {
		cut := many[:n]
		if scans := bytes.Count(cut, []byte{0xff, 0xda}); scans > maxScans+1 && fewScans(cut) {
			t.Fatalf("missed %d scans in %d bytes", scans, n)
		}
	}
	if fewScans(slices.Concat(many[:2], []byte{0xff, 0xe0, 0, 1}, many[2:])) {
		t.Fatal("accepted a segment shorter than its own length")
	}
	for name, tc := range map[string]struct {
		data []byte
		want bool
	}{
		"another format":         {[]byte("GIF89a"), false},
		"only a start":           {[]byte{0xff, 0xd8}, true},
		"stops in a length":      {[]byte{0xff, 0xd8, 0xff, 0xe0, 9}, true},
		"a marker without data":  {[]byte{0xff, 0xd8, 0xff, 0x01, 0xff, 0xd0, 0xff, 0xd9}, true},
		"an escape without scan": {[]byte{0xff, 0xd8, 0xff, 0, 0xff, 0xd9}, false},
		"a second start":         {[]byte{0xff, 0xd8, 0xff, 0xd8, 0xff, 0xd9}, false},
	} {
		if countedFew(tc.data) != tc.want {
			t.Errorf("%s: want %v", name, tc.want)
		}
	}
}
