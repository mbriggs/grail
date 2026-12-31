// Package media measures audio duration and prepares still images, posters and browser playback copies with FFmpeg.
package media

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

// Result contains audio duration in seconds, a PNG still in Poster, or the completed video outputs.
// Close MP4 after saving it, including when only the playback copy succeeded.
type Result struct {
	Warning  error // A second output or cleanup failed after producing a usable result.
	MP4      *os.File
	Poster   []byte
	Duration float64
}

// ErrMedia indicates an unsupported, unreadable or over-budget file.
// Keep the original available for download.
var ErrMedia = errors.New("media: cannot prepare media")

const maxBytes = 256 << 20

// Prepare reads a local upload of at most 256 MiB. It runs ffprobe and
// ffmpeg from PATH with a shared 15 minute deadline. Use a background
// worker with its own CPU, memory and temporary disk limits. A codec failure
// or cleanup failure that leaves a usable output sets Result.Warning and
// returns a nil error.
// Media that takes longer than the deadline is over budget too, so trying again won't help.
func Prepare(ctx context.Context, src io.Reader, media string) (Result, error) {
	return prepare(ctx, src, media, 15*time.Minute)
}

var errSlow = errors.New("media: took too long")

func prepare(ctx context.Context, src io.Reader, media string, limit time.Duration) (result Result, err error) {
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	if src == nil || !supportedMedia(media) {
		return Result{}, ErrMedia
	}
	dir, err := os.MkdirTemp("", "grail-media-")
	if err != nil {
		return Result{}, err
	}
	defer func() { result.finish(&err, os.RemoveAll(dir)) }()
	path := filepath.Join(dir, "original")
	if err = stage(path, src); err != nil {
		return Result{}, err
	}
	// Only the work on the media counts. Its source has limits of its own, and what goes
	// wrong while cleaning up must not disappear behind this error.
	ctx, cancel := context.WithTimeoutCause(ctx, limit, errSlow)
	defer cancel()
	defer func() {
		if slow(ctx, err) {
			err = fmt.Errorf("%w: it took over %v", ErrMedia, limit)
		}
	}()
	if strings.HasPrefix(media, "audio/") {
		return audio(ctx, path)
	}
	if strings.HasPrefix(media, "image/") {
		return still(ctx, path, media)
	}
	return prepareVideo(ctx, path, dir, media)
}

// The caller must still receive and close a successfully opened MP4.
func (r *Result) finish(err *error, cleanup error) {
	if *err != nil {
		errtree.Append(err, cleanup)
		return
	}
	errtree.Append(&r.Warning, cleanup)
}

// slow reports whether our own deadline ended the work, rather than the caller's.
func slow(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) && errors.Is(context.Cause(ctx), errSlow)
}

func supportedMedia(kind string) bool {
	switch kind {
	case "audio/aac", "audio/mp4", "audio/mpeg", "audio/ogg", "audio/webm", "audio/wav", "audio/x-wav", "audio/wave", "audio/flac", "audio/x-flac", "audio/x-m4a",
		"video/mp4", "video/webm", "video/quicktime", "video/ogg", "video/x-matroska", "video/avi", "video/x-msvideo", "video/mpeg":
		return true
	}
	return StillImage(kind)
}

func prepareVideo(ctx context.Context, path, dir, media string) (Result, error) {
	plan, err := inspect(ctx, path, media)
	if err != nil {
		return Result{}, err
	}
	poster, posterErr := preview(ctx, path, 10*time.Second)
	if posterErr != nil && !errors.Is(posterErr, ErrMedia) {
		return Result{}, posterErr
	}
	if len(plan) == 0 {
		return Result{Poster: poster}, posterErr
	}
	mp4, err := convert(ctx, path, filepath.Join(dir, "playable.mp4"), plan)
	if err != nil {
		if posterErr != nil || !errors.Is(err, ErrMedia) && !slow(ctx, err) {
			return Result{}, err
		}
		return Result{Poster: poster, Warning: fmt.Errorf("playback copy: %w", err)}, nil
	}
	if posterErr != nil {
		return Result{MP4: mp4, Warning: fmt.Errorf("poster: %w", posterErr)}, nil
	}
	return Result{Poster: poster, MP4: mp4}, nil
}

func convert(ctx context.Context, path, output string, plan []string) (*os.File, error) {
	plan = append(plan, "-threads", "2", "-movflags", "+faststart", "-fs", strconv.Itoa(maxBytes), output)
	if err := run(ctx, "ffmpeg", path, nil, 0, plan...); err != nil {
		return nil, err
	}
	info, err := os.Stat(output)
	if err != nil {
		return nil, err
	}
	if info.Size() == 0 || info.Size() >= maxBytes {
		return nil, ErrMedia
	}
	// Unix keeps the descriptor readable after removing the temporary directory.
	// #nosec G304 -- convert opens only playable.mp4 inside Prepare's private temporary directory.
	return os.Open(output)
}

func preview(parent context.Context, path string, limit time.Duration) ([]byte, error) {
	// Once selects the next keyframe, scene change or frame at five
	// seconds. Loop the first frame for clips with no second match.
	const selectFrame = "select='eq(n,0)+eq(key,1)+gt(scene,0.015)+gte(t,5)',loop=loop=-1:size=2,trim=start_frame=1,"
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	return frame(parent, ctx, path, videoInput(), "-map", "0:V:0", "-frames:v", "1", "-vf", selectFrame+fit(1200, 800))
}

func frame(parent, ctx context.Context, path string, input []string, args ...string) ([]byte, error) {
	var poster bytes.Buffer
	args = append(args, "-threads", "1", "-pix_fmt", "rgba", "-c:v", "png", "-f", "image2pipe", "pipe:1")
	err := runWith(ctx, "ffmpeg", path, &poster, 4<<20, input, args...)
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) || err == nil && poster.Len() == 0 {
		return nil, ErrMedia
	}
	if err != nil {
		return nil, err
	}
	return poster.Bytes(), nil
}

func stage(path string, src io.Reader) error {
	// #nosec G304 -- Prepare stages only the fixed name original in its private temporary directory.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(src, maxBytes+1))
	if err == nil && (n == 0 || n > maxBytes) {
		err = ErrMedia
	}
	errtree.Append(&err, f.Close())
	return err
}

func fit(w, h int) string {
	// Clamp after scaling. force_divisible_by can round a thin edge to zero.
	ratio := fmt.Sprintf("min(1,min(%d/iw,%d/ih))", w, h)
	return fmt.Sprintf("scale=w='max(2,2*trunc(iw*%[1]s/2))':h='max(2,2*trunc(ih*%[1]s/2))'", ratio)
}

func scale(w, h int) string {
	return "scale=w='min(" + strconv.Itoa(w) + ",max(2,iw))':h='min(" + strconv.Itoa(h) + ",max(2,ih))':force_original_aspect_ratio=decrease"
}

type stream struct {
	Kind        string `json:"codec_type"`
	Codec       string `json:"codec_name"`
	Pixels      string `json:"pix_fmt"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Disposition struct {
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
}

func inspect(ctx context.Context, path, media string) ([]string, error) {
	var buf bytes.Buffer
	if err := run(ctx, "ffprobe", path, &buf, 64<<10, "-show_entries", "stream=codec_type,codec_name,pix_fmt,width,height:stream_disposition=attached_pic", "-of", "json"); err != nil {
		return nil, err
	}
	var probe struct {
		Streams []stream `json:"streams"`
	}
	if json.Unmarshal(buf.Bytes(), &probe) != nil {
		return nil, ErrMedia
	}
	return playback(probe.Streams, media)
}

func playback(streams []stream, media string) ([]string, error) {
	videos := 0
	compatible := true
	for _, s := range streams {
		switch s.Kind {
		case "video":
			if s.Disposition.AttachedPic != 0 {
				continue
			}
			if s.Height > 0 && s.Width > 16_000_000/s.Height {
				return nil, ErrMedia
			}
			videos++
			compatible = compatible && s.Codec == "h264" && s.Pixels == "yuv420p"
		case "audio":
			compatible = compatible && s.Codec == "aac"
		}
	}
	if videos == 0 {
		return nil, ErrMedia
	}
	args := []string{"-map", "0:V:0", "-map", "0:a:0?", "-map_metadata", "-1", "-map_metadata:s", "-1", "-map_chapters", "-1"}
	if videos == 1 && compatible {
		return append(args, "-c", "copy"), nil
	}
	return append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-vf", fit(1920, 1920), "-c:a", "aac", "-b:a", "128k"), nil
}

type limitedOutput struct {
	buf *bytes.Buffer
	max int
}

func (w limitedOutput) Write(p []byte) (int, error) {
	if len(p) > w.max-w.buf.Len() {
		return 0, ErrMedia
	}
	return w.buf.Write(p)
}

func videoInput() []string {
	return []string{"-format_whitelist", "mov,matroska,ogg,avi,mp3,wav,flac,aac,mpeg"}
}

func run(ctx context.Context, tool, path string, out *bytes.Buffer, max int, args ...string) error {
	return runWith(ctx, tool, path, out, max, videoInput(), args...)
}

func runWith(ctx context.Context, tool, path string, out *bytes.Buffer, max int, formats []string, args ...string) error {
	input := append([]string{"-v", "error", "-protocol_whitelist", "file"}, formats...)
	input = append(input, "-max_pixels", "16000000", "-threads", "2", "-i", path)
	if tool != "ffmpeg" && tool != "ffprobe" {
		return fmt.Errorf("media: unknown tool %q", tool)
	}
	// #nosec G204 -- Only the two codecs above run. Arguments are generated options and paths in our temporary directory.
	cmd := exec.CommandContext(ctx, tool, append(input, args...)...)
	// The codec processes have no use for application credentials.
	cmd.Env = []string{"LC_ALL=C"}
	if out != nil {
		cmd.Stdout = limitedOutput{out, max}
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return ErrMedia
	}
	return err
}
