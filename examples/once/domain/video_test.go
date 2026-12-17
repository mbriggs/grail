package domain

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/storage/video"
)

func TestVideoPublication(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(1)
	raw := []byte("\x1a\x45\xdf\xa3clip")
	d := Draft{File: upload("clip.webm", raw)}
	render := func(p Post) ([]byte, error) { return []byte("posted"), nil }
	if _, err := d.Publish(ctx, db, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Viewer: 2, Room: 1, ID: 1}
	playback := bytes.Repeat([]byte("video"), partSize/4)
	deleted := false
	calls := 0
	process := func(ctx context.Context, src io.Reader, kind string) (video.Result, error) {
		calls++
		if got, err := io.ReadAll(src); err != nil || !bytes.Equal(got, raw) || kind != "video/webm" {
			t.Fatal(got, err, kind)
		}
		// A concurrent edit or deletion must be able to use the only connection.
		query := "UPDATE messages SET body='updated' WHERE id=1"
		if deleted {
			query = "DELETE FROM messages WHERE id=2"
		}
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
		f, err := os.CreateTemp(t.TempDir(), "copy")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(playback); err != nil {
			t.Fatal(err)
		}
		return video.Result{Poster: []byte("poster"), MP4: f}, nil
	}
	failure := errors.New("render")
	reject := func(Post) ([]byte, error) { return nil, failure }
	if err := prepareVideo(ctx, db, 1, reject, process); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := ref.Playback(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := ref.Preview(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	update := func(p Post) ([]byte, error) {
		if !p.HasPlayback || !p.HasPreview || !strings.Contains(p.Body.Text, "updated") {
			t.Fatal(p)
		}
		return []byte("replace"), nil
	}
	if err := prepareVideo(ctx, db, 1, update, process); err != nil {
		t.Fatal(err)
	}
	if err := prepareVideo(ctx, db, 1, reject, process); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	r, err := ref.Playback(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(r); err != nil || !bytes.Equal(data, playback) {
		t.Fatal(len(data), err)
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE room_id=1 AND user_id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(make([]byte, 1)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := d.Publish(ctx, db, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	deleted = true
	if err := prepareVideo(ctx, db, 2, reject, process); err != nil || calls != 3 {
		t.Fatal(err, calls)
	}
	if _, err := db.Exec("DELETE FROM messages"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM message_video_parts").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	poll := PrepareVideos(db, reject)
	for _, want := range []bool{true, true, false} {
		if ran, err := poll(ctx); err != nil || ran != want {
			t.Fatal(ran, err)
		}
	}
}

func TestVideoRedelivery(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(1)
	raw := []byte("\x00\x00\x00\x14ftypisom\x00\x00\x00\x00mp42")
	d := Draft{File: upload("clip.mp4", raw)}
	render := func(p Post) ([]byte, error) { return []byte("append"), nil }
	if _, err := d.Publish(ctx, db, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Viewer: 2, Room: 1, ID: 1}
	var updates int
	update := func(p Post) ([]byte, error) {
		updates++
		if !p.HasPreview || p.HasPlayback || !p.Video() {
			t.Fatal(p)
		}
		return []byte("replace"), nil
	}
	first := func(context.Context, io.Reader, string) (video.Result, error) {
		return video.Result{Poster: []byte("first")}, nil
	}
	late := func(context.Context, io.Reader, string) (video.Result, error) {
		if err := prepareVideo(ctx, db, 1, update, first); err != nil {
			t.Fatal(err)
		}
		return video.Result{Poster: []byte("late")}, nil
	}
	if err := prepareVideo(ctx, db, 1, update, late); err != nil {
		t.Fatal(err)
	}
	if poster, err := ref.Preview(ctx, db); err != nil || string(poster) != "first" || updates != 1 {
		t.Fatal(string(poster), updates, err)
	}
	if _, err := ref.Playback(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := d.Publish(ctx, db, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	broken := func(context.Context, io.Reader, string) (video.Result, error) { return video.Result{}, video.ErrMedia }
	if err := prepareVideo(ctx, db, 2, update, broken); err != nil || updates != 1 {
		t.Fatal(err, updates)
	}
	ref.ID = 2
	_, file, err := ref.File(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(file); err != nil || !bytes.Equal(got, raw) {
		t.Fatal(got, err)
	}
}

func TestReplacedVideo(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(1)
	d := Draft{File: upload("old.webm", []byte("\x1a\x45\xdf\xa3clip"))}
	render := func(Post) ([]byte, error) { return []byte("posted"), nil }
	if _, err := d.Publish(ctx, db, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Room: 1, Viewer: 1, ID: 1}
	_, download, err := ref.File(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	err = prepareVideo(ctx, db, 1, render, func(_ context.Context, src io.Reader, _ string) (video.Result, error) {
		called = true
		if _, err := db.Exec(`DELETE FROM message_files WHERE message_id=1;
INSERT INTO message_files(message_id,filename,byte_size,media_type) VALUES(1,'new.webm',8,'video/webm');
INSERT INTO message_file_parts VALUES(1,0,x'1a45dfa36e657721')`); err != nil {
			t.Fatal(err)
		}
		for _, r := range []io.Reader{download, src} {
			if got, err := io.ReadAll(r); len(got) != 0 || !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("read replacement %x: %v", got, err)
			}
		}
		return video.Result{Poster: []byte("stale")}, nil
	})
	if err != nil || !called {
		t.Fatal("video processing", err)
	}
	if got, err := ref.Preview(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("published stale poster %q: %v", got, err)
	}
}
