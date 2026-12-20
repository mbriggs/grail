package storage

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

// A B C
// D E F
// Give each cell its own JPEG blocks so the labels survive compression.
func phoneJPEG(t testing.TB, order binary.AppendByteOrder, orientation uint16) []byte {
	t.Helper()
	im := image.NewGray(image.Rect(0, 0, 48, 32))
	for i := range im.Pix {
		im.Pix[i] = byte(20 + 40*((i/48/16)*3+(i%48)/16))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, im, nil); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	header := []byte("II")
	if order == binary.BigEndian {
		header = []byte("MM")
	}
	header = order.AppendUint16(header, 42)
	header = order.AppendUint32(header, 8)
	header = order.AppendUint16(header, 1)
	header = order.AppendUint16(header, 0x112)
	header = order.AppendUint16(header, 3)
	header = order.AppendUint32(header, 1)
	header = order.AppendUint16(header, orientation)
	header = append(header, make([]byte, 6)...)
	const tiffSize = 26 // header, one orientation entry and the next-directory offset
	if len(header) != tiffSize {
		t.Fatal("unexpected TIFF size", len(header))
	}
	prefix := binary.BigEndian.AppendUint16([]byte{0xff, 0xd8, 0xff, 0xe1}, tiffSize+8)
	prefix = append(prefix, "Exif\x00\x00"...)
	return append(append(prefix, header...), data[2:]...)
}

func TestPhoneOrientation(t *testing.T) {
	for i, labels := range []string{"ABCDEF", "CBAFED", "FEDCBA", "DEFABC", "ADBECF", "DAEBFC", "FCEBDA", "CFBEAD"} {
		for _, order := range []binary.AppendByteOrder{binary.BigEndian, binary.LittleEndian} {
			raw := phoneJPEG(t, order, uint16(i+1))
			for _, limit := range []int{64, 24} {
				img, err := png.Decode(bytes.NewReader(Thumbnail(raw, limit, 64)))
				if err != nil {
					t.Fatal(err)
				}
				cols, rows := 3, 2
				if i >= 4 {
					cols, rows = 2, 3
				}
				size := min(limit/cols, 16)
				if img.Bounds() != image.Rect(0, 0, cols*size, rows*size) {
					t.Fatalf("orientation %d: %v", i+1, img.Bounds())
				}
				for j, label := range labels {
					r, _, _, _ := img.At(j%cols*size+size/2, j/cols*size+size/2).RGBA()
					if got := 'A' + rune((r>>8)/40); got != label {
						t.Fatalf("orientation %d cell %d got %c want %c", i+1, j, got, label)
					}
				}
			}
		}
	}
}

func TestExifBounds(t *testing.T) {
	raw := phoneJPEG(t, binary.BigEndian, 6)
	// SOI, APP1 marker and length, Exif identifier, then the TIFF header.
	const start = 12
	segment := raw[start:38]
	for n := 0; n < 34; n++ {
		if jpegOrientation(raw[:n]) != 1 {
			t.Fatalf("truncated segment at %d", n)
		}
	}
	for n := 0; n < 22; n++ {
		if exifOrientation(segment[:n]) != 1 {
			t.Fatalf("truncated directory at %d", n)
		}
	}
	for _, offset := range []int{0, 3, 4, 7, 8, 10, 13, 14, 19} {
		bad := bytes.Clone(raw)
		bad[start+offset] = 255
		if jpegOrientation(bad) != 1 {
			t.Fatalf("accepted bad TIFF offset %d", offset)
		}
		preview, err := png.DecodeConfig(bytes.NewReader(Thumbnail(bad, 64, 64)))
		if err != nil || preview.Width != 48 || preview.Height != 32 {
			t.Fatalf("lost image at %d: %v %v", offset, preview, err)
		}
	}
	for _, marker := range [][]byte{{0xff, 0xda, 0, 2}, {0xff, 0xd9, 0, 2}, {0xff, 0xe1, 0, 1}, {0xff, 0xe1, 255, 255}} {
		with := append([]byte{0xff, 0xd8}, marker...)
		if jpegOrientation(append(with, raw[2:]...)) != 1 {
			t.Fatalf("read past %x", marker)
		}
	}
	// Padding and unrelated APP segments, including non-Exif APP1.
	prefix := []byte{0xff, 0xd8, 0xff, 0xff, 0xe0, 0, 2, 0xff, 0xe1, 0, 5, 'x', 'm', 'p'}
	if jpegOrientation(append(prefix, raw[2:]...)) != 6 {
		t.Fatal("missed Exif after XMP")
	}
}

func TestImageVariants(t *testing.T) {
	data := phoneJPEG(t, binary.BigEndian, 6)
	source, err := DecodeImage(data)
	if err != nil || source.Format != "jpeg" || source.Bounds() != image.Rect(0, 0, 48, 32) {
		t.Fatal("expected original JPEG pixels", err)
	}
	want := Thumbnail(data, 16, 24)
	clear(data)
	if source.Fit(64, 64).Bounds() != image.Rect(0, 0, 32, 48) || !bytes.Equal(source.Thumbnail(16, 24), want) {
		t.Fatal("independent variants lost the original orientation")
	}
	if source.Thumbnail(1, 0) != nil || new(Image).Fit(1, 1) != nil {
		t.Fatal("invalid dimensions or empty source produced a thumbnail")
	}
}
