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
	// Fail if the still path probes the source or starts a video conversion.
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
