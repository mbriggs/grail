package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestMediaCleanup(t *testing.T) {
	var err error
	output := Result{Poster: []byte("preview"), Warning: ErrMedia}
	output.finish(&err, os.ErrPermission)
	if err != nil || !errors.Is(output.Warning, os.ErrPermission) || !errors.Is(output.Warning, ErrMedia) || string(output.Poster) != "preview" {
		t.Fatal("usable output", output, err)
	}
	err = io.ErrUnexpectedEOF
	var failed Result
	failed.finish(&err, os.ErrPermission)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, os.ErrPermission) || failed.Warning != nil {
		t.Fatal("failed output", failed, err)
	}
	path := t.TempDir() + "/original"
	if err = stage(path, strings.NewReader("first")); err != nil {
		t.Fatal(err)
	}
	if err = stage(path, strings.NewReader("replacement")); !errors.Is(err, os.ErrExist) {
		t.Fatal("replaced existing input", err)
	}
	if err = run(t.Context(), "other", path, nil, 0); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatal("unexpected tool", err)
	}
}

func TestPlayback(t *testing.T) {
	h264 := stream{Kind: "video", Codec: "h264", Pixels: "yuv420p"}
	aac := stream{Kind: "audio", Codec: "aac"}
	for _, tc := range []struct {
		kind   string
		want   string
		tracks []stream
	}{
		{kind: "video/mp4", tracks: []stream{h264, aac}, want: "copy"},
		{kind: "video/mp4", tracks: []stream{h264}, want: "copy"},
		{kind: "video/quicktime", tracks: []stream{h264}, want: "copy"},
		{kind: "video/quicktime", tracks: []stream{h264, aac}, want: "copy"},
		{kind: "video/mp4", tracks: []stream{h264, h264}, want: "libx264"},
		{kind: "video/mp4", tracks: []stream{h264, {Kind: "audio", Codec: "opus"}}, want: "libx264"},
		{kind: "video/quicktime", tracks: []stream{{Kind: "video", Codec: "hevc"}, aac}, want: "libx264"},
	} {
		args, err := playback(tc.tracks, tc.kind)
		if err != nil || tc.want == "" && len(args) != 0 || tc.want != "" && !slices.Contains(args, tc.want) {
			t.Fatal(tc, args, err)
		}
	}
	if _, err := playback([]stream{aac}, "video/mp4"); !errors.Is(err, ErrMedia) {
		t.Fatal(err)
	}
}

func TestPrepare(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TMPDIR", dir)
	tool := func(name, body string) {
		t.Helper()
		testcases.WriteExecutable(t, dir, name, "#!/bin/sh\n"+body)
	}
	t.Setenv("RESET_KEY", "private")
	tool("ffprobe", `[ -z "$RESET_KEY" ] || exit 1
 case "$*" in
 *"-protocol_whitelist file -format_whitelist mov,matroska,ogg,avi"*) ;;
 *) exit 1 ;;
 esac
 echo '{"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"}]}'`)
	tool("ffmpeg", `for last do :; done
 case "$last" in
 pipe:1) case "$*" in
 *"0:V:0"*"gt(scene,0.015)+gte(t,5)"*"trim=start_frame=1"*) printf poster ;;
 *) exit 1 ;;
 esac ;;
 *) printf playable > "$last" ;;
 esac`)
	prepare := func(kind string) (Result, error) { return Prepare(t.Context(), strings.NewReader("input"), kind) }
	plain, err := prepare("video/mp4")
	if err != nil || plain.Warning != nil || plain.MP4 == nil || string(plain.Poster) != "poster" {
		t.Fatal(plain, err)
	}
	if plain.MP4 != nil {
		defer func() {
			if closeErr := plain.MP4.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}()
	}
	copy, err := prepare("video/quicktime")
	if err != nil || copy.Warning != nil || copy.MP4 == nil {
		t.Fatal(copy, err)
	}
	defer testcases.Close(t, copy.MP4)
	if b, readAllErr := io.ReadAll(copy.MP4); readAllErr != nil || string(b) != "playable" {
		t.Fatal(string(b), readAllErr)
	}
	tool("ffmpeg", `for last do :; done
 case "$last" in
 pipe:1) printf truncated; exit 2 ;;
 *) printf playable > "$last" ;;
 esac`)
	clip, err := prepare("video/quicktime")
	if err != nil || !errors.Is(clip.Warning, ErrMedia) || clip.MP4 == nil || clip.Poster != nil {
		t.Errorf("failed poster lost playback or retained partial data: %+v, %v", clip, err)
	}
	if clip.MP4 != nil {
		testcases.Close(t, clip.MP4)
	}
	tool("ffmpeg", `for last do :; done
 case "$last" in
 pipe:1) printf poster ;;
 *) printf truncated > "$last"; exit 2 ;;
 esac`)
	still, err := prepare("video/quicktime")
	if err != nil || !errors.Is(still.Warning, ErrMedia) || still.MP4 != nil || string(still.Poster) != "poster" {
		t.Errorf("failed transcode lost poster or retained partial data: %+v, %v", still, err)
	}
	// A missing output after a successful exit is a storage error. Keep
	// it retryable even if the other output is available.
	tool("ffmpeg", `for last do :; done
 if [ "$last" = pipe:1 ]; then printf poster; fi`)
	if got, err := prepare("video/quicktime"); !errors.Is(err, os.ErrNotExist) || got.MP4 != nil || got.Poster != nil {
		t.Fatal(got, err)
	}
	tool("ffmpeg", "exit 2")
	if _, err := prepare("video/quicktime"); !errors.Is(err, ErrMedia) {
		t.Fatal(err)
	}
	if _, err := prepare("video/mp4"); !errors.Is(err, ErrMedia) {
		t.Fatal(err)
	}
	tool("ffprobe", "echo invalid")
	if _, err := prepare("video/mp4"); !errors.Is(err, ErrMedia) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Prepare(ctx, strings.NewReader("input"), "video/mp4"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Prepare(t.Context(), strings.NewReader(""), "video/mp4"); !errors.Is(err, ErrMedia) {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if _, err := (limitedOutput{&b, 1}).Write([]byte("xx")); !errors.Is(err, ErrMedia) || b.Len() != 0 {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
}

func TestAudioDuration(t *testing.T) {
	if _, err := Prepare(t.Context(), nil, "audio/webm"); !errors.Is(err, ErrMedia) {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		probe string
		want  float64
	}{
		{`{"streams":[{}],"format":{"duration":"2.008"}}`, 2.008},
		{`{"streams":[{"duration":"2.04"}],"format":{"duration":"7"}}`, 2.04},
		{`{"streams":[],"format":{"duration":"4"}}`, 0},
		{`{"streams":[{"duration":"NaN"}],"format":{"duration":"+Inf"}}`, 0},
		{`{"streams":[{"duration":"-1"}]}`, 0},
		{"invalid", 0},
	} {
		script := "#!/bin/sh\ncase \"$*\" in *'-select_streams a:0'*) echo '" + tc.probe + "' ;; *) exit 1 ;; esac"
		testcases.WriteExecutable(t, dir, "ffprobe", script)
		r, err := Prepare(t.Context(), strings.NewReader("input"), "audio/webm")
		if r.Duration != tc.want || r.MP4 != nil || r.Poster != nil || (tc.want == 0 && !errors.Is(err, ErrMedia)) || (tc.want != 0 && err != nil) {
			t.Fatalf("%s: %+v, %v", tc.probe, r, err)
		}
	}
}

func TestVideoTracks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		want         error
		name, tracks string
	}{
		{name: "oversized", tracks: `{"codec_type":"video","width":4000,"height":4001}`, want: ErrMedia},
		{name: "cover only", tracks: `{"codec_type":"video","codec_name":"mjpeg","disposition":{"attached_pic":1}}`, want: ErrMedia},
		{name: "4:4:4", tracks: `{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv444p"}`, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "#!/bin/sh\necho '{\"streams\":[" + tc.tracks + "]}'"
			testcases.WriteExecutable(t, dir, "ffprobe", script)
			args, err := inspect(t.Context(), "input", "video/mp4")
			if !errors.Is(err, tc.want) || err == nil && (!slices.Contains(args, "libx264") || !slices.Contains(args, "0:V:0")) {
				t.Fatal(args, err)
			}
		})
	}
}

func TestPreviewDeadline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	testcases.WriteExecutable(t, dir, "ffmpeg", "#!/bin/sh\nexec /bin/sleep 5")
	if _, err := preview(t.Context(), "clip", 50*time.Millisecond); !errors.Is(err, ErrMedia) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := preview(ctx, "clip", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPrepareRejectsUnknownMediaBeforeReading(t *testing.T) {
	for _, kind := range []string{"application/octet-stream", "text/plain", "image/svg+xml", "audio/unknown", "video/unknown", ""} {
		_, err := Prepare(t.Context(), unreadableMedia{}, kind)
		if !errors.Is(err, ErrMedia) {
			t.Fatalf("%q: %v", kind, err)
		}
	}
}

type unreadableMedia struct{}

func (unreadableMedia) Read([]byte) (int, error) { panic("unsupported input read") }

// The poster is ready long before a film that takes too long to convert.
func TestSlowConversion(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TMPDIR", dir)
	testcases.WriteExecutable(t, dir, "ffprobe", `#!/bin/sh
echo '{"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"}]}'`)
	testcases.WriteExecutable(t, dir, "ffmpeg", `#!/bin/sh
for last do :; done
case "$last" in
pipe:1) printf poster ;;
*) exec /bin/sleep 30 ;;
esac`)
	film := func(ctx context.Context, limit time.Duration) (Result, error) {
		return prepare(ctx, strings.NewReader("input"), "video/mp4", limit)
	}
	got, err := film(t.Context(), 2*time.Second)
	if err != nil || string(got.Poster) != "poster" || got.MP4 != nil || !errors.Is(got.Warning, context.DeadlineExceeded) {
		t.Error(got, err)
	}
	// The caller's own deadline is a reason to try again.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = film(ctx, time.Minute)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrMedia) {
		t.Error(err)
	}
	testcases.WriteExecutable(t, dir, "ffprobe", "#!/bin/sh\nexec /bin/sleep 30")
	_, err = film(t.Context(), 100*time.Millisecond)
	if !errors.Is(err, ErrMedia) || errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	// Files that stay behind are a problem of this machine, so they must show.
	testcases.WriteExecutable(t, dir, "ffprobe", "#!/bin/sh\n/bin/chmod 500 '"+dir+"'/grail-media-*\nexec /bin/sleep 30")
	_, err = film(t.Context(), time.Second)
	if !errors.Is(err, ErrMedia) || !errors.Is(err, os.ErrPermission) {
		t.Error(err)
	}
	left, globErr := filepath.Glob(filepath.Join(dir, "grail-media-*"))
	if globErr != nil || len(left) != 1 {
		t.Fatal(left, globErr)
	}
	if chmodErr := os.Chmod(left[0], 0o700); chmodErr != nil { //nolint:gosec // So that the test can clean up.
		t.Error(chmodErr)
	}
}
