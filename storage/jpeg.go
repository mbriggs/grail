package storage

import (
	"bytes"
	"encoding/binary"
	"image"

	"golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
)

// Walk header segments only. Ignore unreadable metadata on an otherwise
// decodable image. Never scan compressed pixels for an Exif signature.
func jpegOrientation(data []byte) int {
	if !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		return 1
	}
	data = data[2:]
	for len(data) >= 4 && data[0] == 0xff {
		marker := data[1]
		if marker == 0xff {
			data = data[1:]
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			break
		}
		size := int(binary.BigEndian.Uint16(data[2:]))
		if size < 2 || size > len(data)-2 {
			break
		}
		segment := data[4 : 2+size]
		if marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return exifOrientation(segment[6:])
		}
		data = data[2+size:]
	}
	return 1
}

// The primary TIFF directory holds orientation inline as one SHORT.
// Do not follow offsets to thumbnails, nested directories or value data.
func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := order.Uint32(tiff[4:])
	if offset < 8 || int64(offset) > int64(len(tiff))-2 {
		return 1
	}
	dir := tiff[offset:]
	count := int(order.Uint16(dir))
	dir = dir[2:]
	if count > len(dir)/12 {
		return 1
	}
	for i := range count {
		entry := dir[i*12:]
		if order.Uint16(entry) != 0x112 {
			continue
		}
		if order.Uint16(entry[2:]) == 3 && order.Uint32(entry[4:]) == 1 {
			if n := order.Uint16(entry[8:]); n >= 1 && n <= 8 {
				return int(n)
			}
		}
		break
	}
	return 1
}

// Scale and orient in one pass, allocating only the output raster.
// JPEG coordinates start at (0,0). The matrix maps pixel edges.
func orientedThumbnail(src image.Image, orientation, width, height int) *image.RGBA {
	b := src.Bounds()
	w, h := float64(width), float64(height)
	x, y := w/float64(b.Dx()), h/float64(b.Dy())
	if orientation >= 5 {
		x, y = h/float64(b.Dx()), w/float64(b.Dy())
	}
	matrix := [...]f64.Aff3{
		2: {-x, 0, w, 0, y, 0},
		3: {-x, 0, w, 0, -y, h},
		4: {x, 0, 0, 0, -y, h},
		5: {0, y, 0, x, 0, 0},
		6: {0, -y, w, x, 0, 0},
		7: {0, -y, w, -x, 0, h},
		8: {0, y, 0, -x, 0, h},
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Transform(dst, matrix[orientation], src, b, draw.Src, nil)
	return dst
}
