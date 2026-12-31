# Preview a product video

A supplier sends a demonstration clip. Give the catalog a small PNG poster and prepare an MP4 for the product page. Keep the original available for download if conversion fails.

## Try a short clip {#clip}

Install FFmpeg and ffprobe on the worker’s PATH. This test uses the color source, MPEG-4 encoder, libx264 and PNG. Run it in the [shop](/guides/shop). Create a `photos` directory if you skipped [portraits](/guides/portrait).

Put this test in `photos/video_test.go`. It makes a one-second clip in a temporary directory. The original uses an MP4 container with an older video codec, so the worker should produce a separate playback copy.

```go
package photos

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/storage/media"
)

func TestProductVideo(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "demo.mp4")
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi",
		"-i", "color=blue:s=320x180:d=1", "-c:v", "mpeg4", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create clip: %v %s", err, out)
	}
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	upload, err := storage.SpoolUpload(src, "demo.mp4", "video/mp4", 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer upload.Close()
	kind, err := upload.MediaType()
	if err != nil || kind != "video/mp4" {
		t.Fatal(kind, err)
	}
	result, err := media.Prepare(ctx, upload, kind)
	if err != nil {
		t.Fatal(err)
	}
	if result.MP4 == nil {
		t.Fatal("missing playback copy", result.Warning)
	}
	defer result.MP4.Close()
	if result.Warning != nil {
		t.Fatal(result.Warning)
	}
	thumb := storage.Thumbnail(result.Poster, 160, 90)
	if thumb == nil {
		t.Fatal("missing poster thumbnail")
	}
	img, err := storage.DecodeImage(thumb)
	if err != nil {
		t.Fatal(err)
	}
	if img.Format != "png" || img.Bounds().Dx() != 160 || img.Bounds().Dy() != 90 {
		t.Fatal(img.Format, img.Bounds())
	}
}
```

```bash
go mod tidy
go test -count=1 -v ./photos -run '^TestProductVideo$'
```

## Publish only completed outputs {#worker}

In the shop, [enqueue work](/guides/restocks) with the stored file key. An open upload belongs to the request. Reopen the stored file in the worker. Give the worker separate CPU, disk, memory and network limits. Codec flags alone cannot isolate a decoder.

Check the result before adding URLs to a product.

- If conversion returns [media.ErrMedia](https://pkg.go.dev/github.com/mbriggs/grail/storage/media#ErrMedia), keep the download link. Retrying the same unsupported file wastes worker time.
- A warning means one output failed. Save the useful output and report the warning. Close any returned MP4 after copying it.
- A video with no warning has both a poster and an MP4. Browsers can already play an H.264 clip with 8-bit 4:2:0 pixels and AAC audio, so Grail copies it into a new MP4 without encoding it again. The copy leaves out metadata such as the location. Keep the original’s download policy. A media type alone never authorizes inline display.
- For audio, read `Duration` in seconds. For a supported still image, look for a PNG in `Poster`. The installed codecs determine which formats the worker can read.

Serve a generated playback copy with [storage.ServeMP4](https://pkg.go.dev/github.com/mbriggs/grail/storage#ServeMP4) after checking access. Use the same [single-range policy](/guides/portrait#ranges) when testing seeks.
