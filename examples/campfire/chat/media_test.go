package chat

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage/media"
)

func TestVideoPublication(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	raw := []byte("\x1a\x45\xdf\xa3clip")
	d := Draft{File: upload("clip.webm", raw)}
	render := func(p Post) ([]byte, error) { return []byte("posted"), nil }
	if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Viewer: accounts.Viewer{UserID: 2}, Room: 1, ID: 1}
	playback := bytes.Repeat([]byte("video"), partSize/4)
	deleted := false
	calls := 0
	process := func(ctx context.Context, src io.Reader, kind string) (media.Result, error) {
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
		return media.Result{Poster: []byte("poster"), MP4: f}, nil
	}
	failure := errors.New("render")
	reject := func(Post) ([]byte, error) { return nil, failure }
	if err := prepareMedia(ctx, records, 1, reject, process); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := ref.Attachment("").Playback(ctx, records); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := ref.Attachment("").Preview(ctx, records); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	update := func(p Post) ([]byte, error) {
		if !p.HasPlayback || !p.HasPreview || !strings.Contains(p.Body.Text, "updated") {
			t.Fatal(p)
		}
		return []byte("replace"), nil
	}
	if err := prepareMedia(ctx, records, 1, update, process); err != nil {
		t.Fatal(err)
	}
	if err := prepareMedia(ctx, records, 1, reject, process); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	r, err := ref.Attachment("").Playback(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(r); err != nil || !bytes.Equal(data, playback) {
		t.Fatal(len(data), err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE room_id=1 AND user_id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(make([]byte, 1)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	deleted = true
	if err := prepareMedia(ctx, records, 2, reject, process); err != nil || calls != 3 {
		t.Fatal(err, calls)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM messages"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM message_video_parts").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	poll, registerErr := PrepareMedia(records, reject)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for _, want := range []bool{true, true, false} {
		if ran, err := poll(ctx); err != nil || ran != want {
			t.Fatal(ran, err)
		}
	}
}

func TestMediaJobRecovery(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for name, script := range map[string]string{
		"ffprobe": `echo '{"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"}]}'`,
		"ffmpeg": `for out do :; done
case "$out" in
 */playable.mp4) printf playback > "$out" ;;
 *) printf poster ;;
esac`,
	} {
		testcases.WriteExecutable(t, dir, name, "#!/bin/sh\n"+script)
	}
	raw := []byte("\x00\x00\x00\x14ftypisom\x00\x00\x00\x00mp42")
	d := Draft{File: upload("clip.mp4", raw)}
	if _, err := d.Publish(ctx, events.Store{DB: records}, 1, 1, func(Post) ([]byte, error) { return []byte("posted"), nil }); err != nil {
		t.Fatal(err)
	}
	poll, registerErr := PrepareMedia(records, func(Post) ([]byte, error) { return []byte("replace"), nil })
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	exec("DELETE FROM message_file_parts WHERE message_id=1")
	if ok, err := poll(ctx); !ok || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("missing original chunk: %v %v", ok, err)
	}
	exec("INSERT INTO message_file_parts(message_id,position,data) VALUES(1,0,?)", raw)
	exec("UPDATE grail_jobs_pending SET available_at=0")
	exec("CREATE TRIGGER interrupt BEFORE DELETE ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'lost ack'); END")
	if ok, err := poll(ctx); !ok || err == nil || !strings.Contains(err.Error(), "lost ack") {
		t.Fatal(ok, err)
	}
	checkHistory(t, db, map[string]int{"message_files WHERE preview=CAST('poster' AS BLOB) AND playable_size=8": 1, "grail_jobs_pending WHERE queue='messages.media'": 1})
	exec("DROP TRIGGER interrupt")
	exec("UPDATE grail_jobs_pending SET available_at=0")
	t.Setenv("PATH", t.TempDir()) // Redelivery must not need the codecs.
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	checkHistory(t, db, map[string]int{"grail_jobs_pending WHERE queue='messages.media'": 0, "grail_cable_messages WHERE payload=CAST('replace' AS BLOB)": 1})
}

func TestVideoRedelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	raw := []byte("\x00\x00\x00\x14ftypisom\x00\x00\x00\x00mp42")
	d := Draft{File: upload("clip.mp4", raw)}
	render := func(p Post) ([]byte, error) { return []byte("append"), nil }
	if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Viewer: accounts.Viewer{UserID: 2}, Room: 1, ID: 1}
	if _, err := db.ExecContext(ctx, `UPDATE messages SET body='<action-text-attachment sgid="bad"></action-text-attachment>' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	var updates int
	update := func(p Post) ([]byte, error) {
		updates++
		if !p.HasPreview || p.HasPlayback || !p.Video() {
			t.Fatal(p)
		}
		return []byte("replace"), nil
	}
	first := func(context.Context, io.Reader, string) (media.Result, error) {
		return media.Result{Poster: []byte("first")}, nil
	}
	late := func(context.Context, io.Reader, string) (media.Result, error) {
		if err := prepareMedia(ctx, records, 1, update, first); err != nil {
			t.Fatal(err)
		}
		return media.Result{Poster: []byte("late")}, nil
	}
	if err := prepareMedia(ctx, records, 1, update, late); err != nil {
		t.Fatal(err)
	}
	if poster, err := ref.Attachment("").Preview(ctx, records); err != nil || string(poster) != "first" || updates != 1 {
		t.Fatal(string(poster), updates, err)
	}
	if _, err := ref.Attachment("").Playback(ctx, records); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	broken := func(context.Context, io.Reader, string) (media.Result, error) { return media.Result{}, media.ErrMedia }
	if err := prepareMedia(ctx, records, 2, update, broken); err != nil || updates != 1 {
		t.Fatal(err, updates)
	}
	ref.ID = 2
	_, file, err := ref.Attachment("").File(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(file); err != nil || !bytes.Equal(got, raw) {
		t.Fatal(got, err)
	}
}

func TestPlaybackWithoutPoster(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	var reports, updates int
	ctx := report.WithSubscriber(t.Context(), "media", func(_ context.Context, event report.Event) {
		if event.Source != "campfire.media" || !errors.Is(event.Err, media.ErrMedia) {
			t.Errorf("unexpected report: %+v", event)
		}
		reports++
	})
	d := Draft{File: upload("clip.webm", []byte("\x1a\x45\xdf\xa3clip"))}
	if _, err := d.Publish(ctx, events.Store{DB: records}, 1, 1, func(Post) ([]byte, error) { return []byte("append"), nil }); err != nil {
		t.Fatal(err)
	}
	update := func(p Post) ([]byte, error) {
		updates++
		if !p.HasPlayback || p.HasPreview {
			t.Error("wrong live media flags", p.HasPlayback, p.HasPreview)
		}
		return []byte("replace"), nil
	}
	first := func(context.Context, io.Reader, string) (media.Result, error) {
		f, err := os.CreateTemp(t.TempDir(), "playable")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("complete"); err != nil {
			t.Fatal(err)
		}
		return media.Result{MP4: f, Warning: media.ErrMedia}, nil
	}
	late := func(context.Context, io.Reader, string) (media.Result, error) {
		if err := prepareMedia(ctx, records, 1, update, first); err != nil {
			t.Fatal(err)
		}
		return media.Result{Poster: []byte("late")}, nil
	}
	if err := prepareMedia(ctx, records, 1, update, late); err != nil {
		t.Fatal(err)
	}
	if err := prepareMedia(ctx, records, 1, update, first); err != nil || reports != 1 || updates != 1 {
		t.Fatalf("redelivery: %d reports, %d updates, %v", reports, updates, err)
	}
	ref := MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	detail, err := ref.Find(ctx, records)
	if err != nil || !detail.Post.HasPlayback || detail.Post.HasPreview {
		t.Fatal("stored playback", detail, err)
	}
}

func TestReplacedVideo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	d := Draft{File: upload("old.webm", []byte("\x1a\x45\xdf\xa3clip"))}
	render := func(Post) ([]byte, error) { return []byte("posted"), nil }
	if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	_, download, err := ref.Attachment("").File(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	err = prepareMedia(ctx, records, 1, render, func(_ context.Context, src io.Reader, _ string) (media.Result, error) {
		called = true
		replacement := Draft{File: upload("new.webm", []byte("\x1a\x45\xdf\xa3new!"))}
		if _, updateErr := ref.Update(ctx, store, replacement, render); updateErr != nil {
			t.Fatal(updateErr)
		}
		for _, r := range []io.Reader{download, src} {
			if got, readAllErr := io.ReadAll(r); len(got) != 0 || !errors.Is(readAllErr, sql.ErrNoRows) {
				t.Errorf("read replacement %x: %v", got, readAllErr)
			}
		}
		return media.Result{Poster: []byte("stale")}, nil
	})
	if err != nil || !called {
		t.Fatal("video processing", err)
	}
	if got, err := ref.Attachment("").Preview(ctx, records); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("published stale poster %q: %v", got, err)
	}
	// Replacing an already processed video must also discard its rendition.
	if _, err := db.ExecContext(t.Context(), `UPDATE message_files SET playable_size=1,preview=x'01',duration=2 WHERE message_id=1;
INSERT INTO message_video_parts VALUES(1,0,x'02')`); err != nil {
		t.Fatal(err)
	}
	if _, err := ref.Update(ctx, store, d, render); err != nil {
		t.Fatal(err)
	}
	var stale bool
	if err := db.QueryRowContext(t.Context(), `SELECT playable_size IS NOT NULL OR preview IS NOT NULL OR duration IS NOT NULL
 OR EXISTS(SELECT 1 FROM message_video_parts) FROM message_files WHERE message_id=1`).Scan(&stale); err != nil || stale {
		t.Fatal("retained previous rendition", stale, err)
	}
}

func TestAudioPublication(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	ref := MessageRef{Viewer: accounts.Viewer{UserID: 1}, Room: 1, ID: 1}
	d := Draft{File: upload("note.mp3", []byte("ID3recording"))}
	render := func(p Post) ([]byte, error) {
		if p.Duration != 0 {
			t.Errorf("new attachment inherited duration %v", p.Duration)
		}
		return []byte("posted"), nil
	}
	if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	reject := func(Post) ([]byte, error) { return nil, errors.New("worker replaced an active player") }
	check := func(seconds float64) {
		t.Helper()
		detail, err := ref.Find(ctx, records)
		if err != nil || detail.Post.Duration != seconds || !detail.Post.Audio() {
			t.Fatal(detail, err)
		}
	}
	process := func(ctx context.Context, src io.Reader, kind string) (media.Result, error) {
		if kind != "audio/mpeg" {
			t.Fatal(kind)
		}
		return media.Result{Duration: 2.04, Warning: io.ErrClosedPipe}, nil
	}
	var reported []report.Event
	audioCtx := report.WithSubscriber(ctx, "audio", func(_ context.Context, event report.Event) {
		reported = append(reported, event)
	})
	if err := prepareMedia(audioCtx, records, 1, reject, process); err != nil {
		t.Fatal(err)
	}
	if len(reported) != 1 || !errors.Is(reported[0].Err, io.ErrClosedPipe) || reported[0].Source != "campfire.media" {
		t.Fatal(reported)
	}
	check(2.04)
	if _, err := ref.Update(ctx, store, d, render); err != nil {
		t.Fatal(err)
	}
	check(0)
	stale := func(ctx context.Context, src io.Reader, kind string) (media.Result, error) {
		_, err := ref.Update(ctx, store, d, render)
		return media.Result{Duration: 7}, err
	}
	if err := prepareMedia(ctx, records, 1, reject, stale); err != nil {
		t.Fatal(err)
	}
	check(0)
}
