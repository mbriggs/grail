package media

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStillImage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte(`#!/bin/sh
echo '{"streams":[{}]}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	// A single image should decode one frame without a video conversion.
	const script = `#!/bin/sh
case "$*" in
  *"-protocol_whitelist file -f "*" -codec_whitelist "*" -max_pixels 16000000 "*" -map 0:v:0 -frames:v 1 "*" -c:v png -f image2pipe pipe:1") ;;
  *) exit 1 ;;
esac
printf '%s %s' "$6" "$8"
`
	tool := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]string{
		"image/tiff": "tiff_pipe tiff",
		"image/heic": "mov hevc",
		"image/avif": "mov av1,libdav1d,libaom-av1",
	} {
		got, err := Prepare(t.Context(), strings.NewReader("photo"), kind)
		if !StillImage(kind) || err != nil || string(got.Poster) != want || got.MP4 != nil {
			t.Errorf("%s: %q, %v", kind, got.Poster, err)
		}
	}
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nprintf partial; exit 1"), 0700); err != nil {
		t.Fatal(err)
	}
	got, err := Prepare(t.Context(), strings.NewReader("bad"), "image/tiff")
	if !errors.Is(err, ErrMedia) || got.Poster != nil {
		t.Fatal(got, err)
	}
	if err := os.Remove(tool); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"image/bmp", "image/png", "image/svg+xml"} {
		if _, err := Prepare(t.Context(), strings.NewReader("photo"), kind); StillImage(kind) || !errors.Is(err, ErrMedia) {
			t.Errorf("%s reached an external codec: %v", kind, err)
		}
	}
}

func TestTileGrid(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	// An embedded thumbnail appears in the top-level streams only.
	const probe = `#!/bin/sh
case "$*" in
  *"stream=index"*) echo '{"stream_groups":[{}],"streams":[{},{},{}]}' ;;
  *"stream_group_component="*) echo '{"stream_groups":[{"type":"Tile Grid","disposition":{"default":1},
    "components":[{"nb_tiles":2,"width":1590,"height":790,"coded_width":1600,"coded_height":800}],
    "streams":[{"width":800,"height":800},{"width":800,"height":800}]}]}' ;;
  *) exit 1 ;;
esac
`
	const decoder = `#!/bin/sh
case "$*" in
  *" -map "*|*" -vf "*) exit 1 ;;
  *" -frames:v 1 -s 1200x596 "*) printf assembled ;;
  *) exit 1 ;;
esac
`
	for name, script := range map[string]string{"ffprobe": probe, "ffmpeg": decoder} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"image/heic", "image/avif"} {
		result, err := Prepare(t.Context(), strings.NewReader("grid"), kind)
		if err != nil || string(result.Poster) != "assembled" {
			t.Fatal(kind, result, err)
		}
	}
	grid := tileGrid{Width: 4000, Height: 4000, CodedWidth: 4000, CodedHeight: 4000, Tiles: 2}
	tiles := []stream{{Width: 2000, Height: 4000}, {Width: 2000, Height: 4000}}
	if size, err := grid.size(tiles); err != nil || size != "800x800" {
		t.Fatal(size, err)
	}
	for _, invalid := range []tileGrid{
		{4000, 4000, 4001, 4000, 2}, // padded canvas over budget
		{4001, 4000, 4000, 4000, 2}, // crop wider than canvas
		{4000, 4000, 4000, 4000, 3}, // missing tile
		{4000, 4000, 4000, 0, 2},
	} {
		if _, err := invalid.size(tiles); !errors.Is(err, ErrMedia) {
			t.Fatal(invalid, err)
		}
	}
	tiles[1].Width++
	if _, err := grid.size(tiles); !errors.Is(err, ErrMedia) {
		t.Fatal("accepted oversized tile set", err)
	}
}
