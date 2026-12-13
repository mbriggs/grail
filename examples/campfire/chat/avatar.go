package chat

import (
	"bytes"
	"image/png"

	"grail/storage"
)

// Decode headers before allocating pixel buffers. Store only decoded image
// content, never an uploaded filename, MIME type or arbitrary trailing bytes.
func avatarPNG(data []byte) ([]byte, error) {
	img, err := storage.DecodeImage(data)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
