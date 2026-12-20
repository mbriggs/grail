package media

import (
	"bytes"
	"context"
	"image/png"
	"os/exec"
	"testing"
	"time"
)

func TestVideoTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=blue:s=64x32:r=2:d=1", "-c:v", "mpeg4", "-f", "matroska", "pipe:1")
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	input, err := cmd.Output()
	if err != nil {
		t.Fatalf("ffmpeg fixture: %v %s", err, diagnostic.String())
	}
	result, err := Prepare(ctx, bytes.NewReader(input), "video/x-matroska")
	if result.MP4 != nil {
		defer func() {
			if closeErr := result.MP4.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}()
	}
	if err != nil || result.Warning != nil || result.MP4 == nil {
		t.Fatal(err, result.Warning)
	}
	config, err := png.DecodeConfig(bytes.NewReader(result.Poster))
	if err != nil || config.Width != 64 || config.Height != 32 {
		t.Fatal(config, err)
	}
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=codec_name,width,height", "-of", "csv=p=0", "pipe:0")
	probe.Stdin = result.MP4
	output, err := probe.CombinedOutput()
	if err != nil || string(bytes.TrimSpace(output)) != "h264,64,32" {
		t.Fatalf("playback: %s %v", output, err)
	}
	mpeg := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=64x32:d=1", "-c:v", "mpeg2video", "-f", "mpeg", "pipe:1")
	program, err := mpeg.Output()
	if err != nil {
		t.Fatal(err)
	}
	playback, err := Prepare(ctx, bytes.NewReader(program), "video/mpeg")
	if playback.MP4 != nil {
		defer func() {
			if closeErr := playback.MP4.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}()
	}
	if err != nil || playback.Warning != nil || playback.MP4 == nil {
		t.Fatal(err, playback.Warning)
	}
}

func TestThinVideoPlayback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, size := range []string{"1x17", "1x900", "4000x1"} {
		//nolint:gosec // The filter and input dimensions are fixed by this fixture.
		cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size="+size+":rate=2:duration=1", "-vf", fit(1920, 1920), "-frames:v", "1", "-pix_fmt", "yuv420p", "-c:v", "libx264", "-threads", "1", "-f", "null", "-")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", size, err, out)
		}
	}
}
