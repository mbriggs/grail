package chat

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/testdata"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRepairStillImage(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	testcases.WriteExecutable(t, dir, "ffprobe", `#!/bin/sh
echo '{"streams":[{}]}'
`)
	testcases.WriteExecutable(t, dir, "ffmpeg", "#!/bin/sh\nprintf partial; exit 1")
	src := []byte("\x00\x00\x00\x10ftypheic\x00\x00\x00\x00")
	d := Draft{File: upload("photo.bin", src)}
	render := func(Post) ([]byte, error) { return []byte("posted"), nil }
	if _, err := d.Publish(ctx, events.Store{DB: records}, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	poll, registerErr := PrepareMedia(records, render)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); err != nil || !ok {
		t.Fatalf("failed codec should finish the job: %v, %v", ok, err)
	}
	if n, skipped, err := RepairPreviews(ctx, records); err != nil || n != 0 || skipped != 1 {
		t.Fatal(n, skipped, err)
	}
	want := testdata.AvatarPNG(t)
	if err := os.WriteFile(filepath.Join(dir, "preview"), want, 0600); err != nil {
		t.Fatal(err)
	}
	testcases.WriteExecutable(t, dir, "ffmpeg", "#!/bin/sh\n/bin/cat \"${0%/*}/preview\"")
	if n, skipped, err := RepairPreviews(ctx, records); err != nil || n != 1 || skipped != 0 {
		t.Fatal(n, skipped, err)
	}
	ref := MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	if got, err := ref.Attachment("").Preview(ctx, records); err != nil || !bytes.Equal(got, want) {
		t.Fatal("missing repaired still", err)
	}
}

func TestRepairPreviews(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	raw := testdata.AvatarPNG(t)
	draft := Draft{File: upload("original.png", raw)}
	render := func(Post) ([]byte, error) { return []byte("posted"), nil }
	if _, err := draft.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	want, err := ref.Attachment("").Preview(ctx, records)
	if err != nil || len(want) == 0 {
		t.Fatal("missing upload preview", err)
	}
	// Put a damaged original and an interrupted write ahead of the next page.
	exec := func(query string) {
		t.Helper()
		if _, execErr := db.ExecContext(ctx, query); execErr != nil {
			t.Fatal(execErr)
		}
	}
	exec(`WITH RECURSIVE seq(id) AS (VALUES(2) UNION ALL SELECT id+1 FROM seq WHERE id<104)
 INSERT INTO messages(id,room_id,creator_id,body,client_message_id,created_at)
 SELECT id,1,1,'',cast(id AS TEXT),1 FROM seq;
 INSERT INTO message_files(message_id,filename,media_type,byte_size)
 SELECT m.id,f.filename,f.media_type,f.byte_size FROM messages m JOIN message_files f ON f.message_id=1 WHERE m.id>1;
 INSERT INTO message_file_parts(message_id,position,data)
 SELECT m.id,0,p.data FROM messages m JOIN message_file_parts p ON p.message_id=1 WHERE m.id>2;
 UPDATE message_file_parts SET data=zeroblob(length(data)) WHERE message_id=3;
 UPDATE message_files SET byte_size=9000000 WHERE message_id=4;
 CREATE TRIGGER interrupt BEFORE UPDATE OF preview ON message_files WHEN NEW.message_id=6
 BEGIN SELECT RAISE(ABORT,'interrupted'); END`)
	if repaired, skipped, repairPreviewsErr := RepairPreviews(ctx, records); repairPreviewsErr == nil || repaired != 1 || skipped != 2 {
		t.Fatalf("interruption: repaired %d, skipped %d: %v", repaired, skipped, repairPreviewsErr)
	}
	exec("DROP TRIGGER interrupt")
	for _, expected := range []int64{99, 0} {
		repaired, skipped, repairPreviewsErr := RepairPreviews(ctx, records)
		if repairPreviewsErr != nil || repaired != expected || skipped != 2 {
			t.Fatalf("resume: repaired %d, skipped %d: %v", repaired, skipped, repairPreviewsErr)
		}
	}
	ref.ID = 104
	if got, previewErr := ref.Attachment("").Preview(ctx, records); previewErr != nil || !bytes.Equal(got, want) {
		t.Fatal("repaired preview differs from upload", previewErr)
	}
	old, err := MessageFiles.Find(ctx, records, ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	if old.PreviewWidth != 8 || old.PreviewHeight != 8 {
		t.Fatal(old.PreviewWidth, old.PreviewHeight)
	}
	// An existing poster needs only its PNG header, even without the source.
	exec(`UPDATE message_files SET preview_width=0,preview_height=0,media_type='video/mp4' WHERE message_id=104;
 DELETE FROM message_file_parts WHERE message_id=104`)
	if repaired, skipped, repairPreviewsErr := RepairPreviews(ctx, records); repairPreviewsErr != nil || repaired != 1 || skipped != 2 {
		t.Fatalf("measure: repaired %d, skipped %d: %v", repaired, skipped, repairPreviewsErr)
	}
	detail, err := ref.Find(ctx, records)
	if err != nil || detail.Post.PreviewWidth != 8 || detail.Post.PreviewHeight != 8 || !detail.Post.Video() {
		t.Fatal("poster size", detail, err)
	}
	if n, err := old.publishPreview(ctx, records, []byte("late")); err != nil || n != 0 {
		t.Fatal("overwrote existing preview", n, err)
	}
	if _, err := ref.Update(ctx, store, Draft{File: upload("replacement.txt", []byte("replacement"))}, render); err != nil {
		t.Fatal(err)
	}
	if n, err := old.publishPreview(ctx, records, want); err != nil || n != 0 {
		t.Fatal("published on replacement", n, err)
	}
}
