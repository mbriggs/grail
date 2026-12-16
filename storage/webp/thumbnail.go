// Package webp encodes Grail thumbnails as WebP without a native codec.
package webp

import (
	"bytes"
	"context"

	"github.com/mayahiro/go-webp"
	"github.com/mbriggs/grail/storage"
)

// Thumbnail fits an image within width and height, preserving transparency.
// A nil result without an error identifies a download-only file.
func Thumbnail(ctx context.Context, data []byte, width, height int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img := storage.Fit(data, width, height)
	if img == nil {
		return nil, nil
	}
	var out bytes.Buffer
	if err := webp.EncodeContext(ctx, &out, img, &webp.Options{Compression: webp.CompressionLossy, Quality: 75}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
