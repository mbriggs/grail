package storage

import (
	"bytes"
	"encoding/binary"
)

// maxCameraPixels is a photo of 50 megapixels, as phones take them.
const maxCameraPixels = 8192 * 6144

// The markers of a frame, which describes the picture. Only the first kind is baseline.
const (
	jpegBaseline  = 0xc0
	jpegLastFrame = 0xcf
	jpegHuffman   = 0xc4
	jpegExtension = 0xc8
	jpegArith     = 0xcc
)

// cameraJPEG reports whether data is the plain kind of JPEG that cameras write: baseline,
// in one scan, with color at a lower resolution than brightness.
//
// At maxCameraPixels such a file costs the decoder less memory than other files do at
// maxImagePixels: up to 6 bytes for each pixel, against 24 for a progressive one in CMYK.
// One scan means that each block is decoded once. Anything unusual, such as a second frame
// or a file that is cut off, is no camera's.
func cameraJPEG(data []byte) bool {
	rest, ok := bytes.CutPrefix(data, []byte{0xff, jpegStart})
	framed := false
	for ok && len(rest) >= 4 && rest[0] == 0xff {
		marker, size := rest[1], int(binary.BigEndian.Uint16(rest[2:]))+2
		if marker < jpegBaseline || marker >= jpegRestart0 && marker <= jpegEnd || size < 4 || size > len(rest) {
			return false
		}
		body := rest[4:size]
		rest = rest[size:]
		switch {
		case marker == jpegScan:
			// The scan has all three components, and the picture ends after it.
			return framed && len(body) > 0 && body[0] == 3 && bytes.HasPrefix(afterScan(rest), []byte{0xff, jpegEnd})
		case marker == jpegBaseline:
			if framed || !reducedColor(body) {
				return false
			}
			framed = true
		case marker <= jpegLastFrame && marker != jpegHuffman && marker != jpegExtension && marker != jpegArith:
			return false
		}
	}
	return false
}

// reducedColor reports whether a frame has brightness at twice the resolution of its two
// colors, in one direction or both.
func reducedColor(frame []byte) bool {
	// Six bytes, the last for the number of components, and three for each of those.
	if len(frame) != 15 || frame[5] != 3 {
		return false
	}
	brightness := frame[7]
	return (brightness == 0x22 || brightness == 0x21 || brightness == 0x12) && frame[10] == 0x11 && frame[13] == 0x11
}
