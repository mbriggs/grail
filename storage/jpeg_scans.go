package storage

import (
	"bytes"
	"encoding/binary"
)

// maxScans is far more than encoders write, which is about ten for a progressive JPEG.
// A scan of 30 bytes can make the decoder visit every block, so without a limit a file of
// 1 MB takes over a minute.
const maxScans = 100

// The markers that the walk below treats differently.
const (
	jpegRestart0 = 0xd0
	jpegRestart7 = 0xd7
	jpegStart    = 0xd8
	jpegEnd      = 0xd9
	jpegScan     = 0xda
	jpegTemp     = 0x01
)

// fewScans reports whether a JPEG has at most maxScans, without decoding it.
//
// Every scan starts with the bytes ff da, so a file with few of those passes, even one
// with the stray bytes that image/jpeg skips. Others have them in their metadata, or in
// a video after the picture. Those have to be well-formed, so that they can be counted.
func fewScans(data []byte) bool {
	return bytes.Count(data, []byte{0xff, jpegScan}) <= maxScans || countedFew(data)
}

// countedFew walks the segments, and returns false for a file that it can't follow.
func countedFew(data []byte) bool {
	if !bytes.HasPrefix(data, []byte{0xff, jpegStart}) {
		return false
	}
	scans := 0
	for rest := data[2:]; len(rest) > 1; {
		if rest[0] != 0xff {
			return false
		}
		marker := rest[1]
		rest = rest[1:]
		switch {
		case marker == 0xff: // Any number of these can come before a marker.
			continue
		case marker == jpegEnd:
			return true
		case marker == 0 || marker == jpegStart:
			return false
		}
		rest = rest[1:]
		if marker == jpegTemp || marker >= jpegRestart0 && marker <= jpegRestart7 {
			continue
		}
		if len(rest) < 2 {
			return true // It ends here, which is the decoder's to refuse.
		}
		size := int(binary.BigEndian.Uint16(rest))
		if size < 2 {
			return false
		}
		rest = rest[min(size, len(rest)):]
		if marker == jpegScan {
			if scans++; scans > maxScans {
				return false
			}
			rest = afterScan(rest)
		}
	}
	return true
}

// afterScan skips a scan's coded data. There, 0xff is followed by zero if it is data, and
// restart markers belong to the scan. Any number of 0xff can come before a marker.
func afterScan(data []byte) []byte {
	for i := bytes.IndexByte(data, 0xff); i >= 0; i = bytes.IndexByte(data, 0xff) {
		at := i + 1
		for at < len(data) && data[at] == 0xff {
			at++
		}
		if at == len(data) {
			break
		}
		escaped := data[at] == 0 && at == i+1
		if !escaped && (data[at] < jpegRestart0 || data[at] > jpegRestart7) {
			return data[at-1:]
		}
		data = data[at+1:]
	}
	return nil
}
