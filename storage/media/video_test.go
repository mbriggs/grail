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
)

func TestPlayback(t *testing.T) {
	h264 := stream{"video", "h264"}
	aac := stream{"audio", "aac"}
	for _, tc := range []struct {
		kind   string
		tracks []stream
		want   string
	}{
		{"video/mp4", []stream{h264, aac}, ""},
		{"video/mp4", []stream{h264}, ""},
		{"video/quicktime", []stream{h264}, "copy"},
		{"video/quicktime", []stream{h264, aac}, "copy"},
		{"video/mp4", []stream{h264, h264}, "libx264"},
		{"video/mp4", []stream{h264, {"audio", "opus"}}, "libx264"},
		{"video/quicktime", []stream{{"video", "hevc"}, aac}, "libx264"},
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
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("RESET_KEY", "private")
	tool("ffprobe", `[ -z "$RESET_KEY" ] || exit 1
 case "$*" in
 *"-protocol_whitelist file -format_whitelist mov,matroska,ogg,avi"*) ;;
 *) exit 1 ;;
 esac
 echo '{"streams":[{"codec_type":"video","codec_name":"h264"}]}'`)
	tool("ffmpeg", `for last do :; done
 case "$last" in
 pipe:1) printf poster ;;
 *) printf playable > "$last" ;;
 esac`)
	prepare := func(kind string) (Result, error) { return Prepare(t.Context(), strings.NewReader("input"), kind) }
	plain, err := prepare("video/mp4")
	if err != nil || plain.MP4 != nil || string(plain.Poster) != "poster" {
		t.Fatal(plain, err)
	}
	copy, err := prepare("video/quicktime")
	if err != nil || copy.MP4 == nil {
		t.Fatal(copy, err)
	}
	defer copy.MP4.Close()
	if b, err := io.ReadAll(copy.MP4); err != nil || string(b) != "playable" {
		t.Fatal(string(b), err)
	}
	tool("ffmpeg", "exit 2")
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
		if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		r, err := Prepare(t.Context(), strings.NewReader("input"), "audio/webm")
		if r.Duration != tc.want || r.MP4 != nil || r.Poster != nil || (tc.want == 0 && !errors.Is(err, ErrMedia)) || (tc.want != 0 && err != nil) {
			t.Fatalf("%s: %+v, %v", tc.probe, r, err)
		}
	}
}
