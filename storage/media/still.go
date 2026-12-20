package media

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/storage/internal/dimensions"
)

// StillImage reports whether Prepare handles this image type in a worker.
// Use storage.Thumbnail for PNG, JPEG, GIF and WebP.
func StillImage(kind string) bool {
	return stillInput(kind) != nil
}

// Force both the container and decoder. A failing image must never fall
// through to video probing or select a different installed image codec.
func stillInput(kind string) []string {
	switch kind {
	case "image/tiff":
		return []string{"-f", "tiff_pipe", "-codec_whitelist", "tiff"}
	case "image/avif":
		return []string{"-f", "mov", "-codec_whitelist", "av1,libdav1d,libaom-av1"}
	case "image/heic":
		return []string{"-f", "mov", "-codec_whitelist", "hevc"}
	}
	return nil
}

func still(parent context.Context, path, kind string) (Result, error) {
	input := stillInput(kind)
	if input == nil {
		return Result{}, ErrMedia
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	args := []string{"-map", "0:v:0", "-frames:v", "1", "-vf", scale(1200, 800)}
	if kind != "image/tiff" {
		size, err := gridSize(ctx, path, input)
		if errors.Is(err, context.DeadlineExceeded) && parent.Err() == nil {
			return Result{}, ErrMedia
		}
		if err != nil {
			return Result{}, err
		}
		if size != "" {
			// Mapping the first stream selects a single tile. FFmpeg's
			// automatic grid assembly requires output sizing instead of -vf.
			args = []string{"-frames:v", "1", "-s", size}
		}
	}
	poster, err := frame(parent, ctx, path, input, args...)
	return Result{Poster: poster}, err
}

type tileGrid struct {
	Width, Height int
	CodedWidth    int `json:"coded_width"`
	CodedHeight   int `json:"coded_height"`
	Tiles         int `json:"nb_tiles"`
}

func gridSize(ctx context.Context, path string, input []string) (string, error) {
	// Older ffprobe builds understand single images but have no stream
	// group fields. Only request those fields for a grouped image.
	var probe struct {
		Streams []struct{ Disposition struct{ Default int } }
		Groups  []struct {
			Type        string
			Components  []tileGrid
			Streams     []stream
			Disposition struct{ Default int }
		} `json:"stream_groups"`
	}
	read := func(entries string) error {
		var buf bytes.Buffer
		if err := runWith(ctx, "ffprobe", path, &buf, 64<<10, input, "-show_entries", entries, "-of", "json=compact=1"); err != nil {
			return err
		}
		if json.Unmarshal(buf.Bytes(), &probe, json.MatchCaseInsensitiveNames(true)) != nil {
			return ErrMedia
		}
		return nil
	}
	if err := read("stream=index:stream_disposition=default"); err != nil {
		return "", err
	}
	if len(probe.Groups) == 0 {
		if len(probe.Streams) == 1 || len(probe.Streams) > 1 && probe.Streams[0].Disposition.Default == 1 {
			return "", nil
		}
		return "", ErrMedia
	}
	// A separate embedded thumbnail is not part of the grid.
	probe.Groups = nil
	const fields = "stream_group=type:stream_group_disposition=default:stream_group_stream=width,height:" +
		"stream_group_component=width,height,coded_width,coded_height,nb_tiles"
	if err := read(fields); err != nil {
		return "", err
	}
	for _, group := range probe.Groups {
		if group.Type == "Tile Grid" && group.Disposition.Default == 1 && len(group.Components) == 1 {
			return group.Components[0].size(group.Streams)
		}
	}
	return "", ErrMedia
}

// FFmpeg's max_pixels applies per tile. Bound both the decoded inputs
// and the assembled canvas, including padding outside the visible crop.
func (g tileGrid) size(tiles []stream) (string, error) {
	const pixels = 16_000_000
	if g.Width <= 0 || g.Height <= 0 || g.Width > g.CodedWidth || g.Height > g.CodedHeight ||
		g.CodedWidth > pixels/g.CodedHeight || g.Tiles != len(tiles) || g.Tiles < 1 {
		return "", ErrMedia
	}
	left := pixels
	for _, t := range tiles {
		if t.Width <= 0 || t.Height <= 0 || t.Width > left/t.Height {
			return "", ErrMedia
		}
		left -= t.Width * t.Height
	}
	w, h := dimensions.Fit(g.Width, g.Height, 1200, 800)
	return fmt.Sprintf("%dx%d", w, h), nil
}
