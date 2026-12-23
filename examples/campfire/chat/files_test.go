package chat

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

type memoryFile struct{ *bytes.Reader }

func (memoryFile) Close() error { return nil }

func upload(name string, data []byte) *storage.Upload {
	return &storage.Upload{Filename: name, File: memoryFile{bytes.NewReader(data)}, Size: int64(len(data))}
}

func TestMessageMediaType(t *testing.T) {
	t.Parallel()
	const webm = "\x1a\x45\xdf\xa3"
	const webkit = "\x00\x00\x00\x20ftypiso5\x00\x00\x00\x01isomiso5hlsfcmfc"
	const mp4 = "\x00\x00\x00\x14ftypisom\x00\x00\x00\x00mp42"
	for _, tc := range []struct{ prefix, declared, want string }{
		{"<script>alert(1)</script>", "audio/mp4", "text/html"},
		{"ID3", "video/webm", "audio/mpeg"},
		{webm, "audio/webm; codecs=opus", "audio/webm"},
		{webm, "audio/mp4", "video/webm"},
		{webkit, "audio/mp4", "audio/mp4"},
		{webkit, "", "application/octet-stream"},
		{webkit[:12], "audio/mp4", "application/octet-stream"},
		{mp4, "audio/mp4", "audio/mp4"},
		{mp4, "audio/webm", "video/mp4"},
		{"OggS\x00", "audio/ogg", "audio/ogg"},
		{"OggS\x00", "video/ogg", "video/ogg"},
		{"\x00\x00\x00\x14ftypqt  ", "", "video/quicktime"},
		{"\x00\x00\x00\x14ftypM4A ", "", "audio/mp4"},
		{"\x00\x00\x00\x14ftypM4A", "audio/mp4", "application/octet-stream"},
	} {
		file := upload("media", []byte(tc.prefix))
		file.DeclaredType = tc.declared
		if got, err := file.MediaType(); err != nil || got != tc.want {
			t.Errorf("%q declared %q: got %q, want %q", tc.prefix, tc.declared, got, tc.want)
		}
	}
}

func TestAttachmentSize(t *testing.T) {
	t.Parallel()
	for limit, want := range map[AttachmentLimit]string{
		0: "unlimited", 1: "1 Byte", 10: "10 Bytes", 1152: "1.13 KB",
		12345: "12.1 KB", 1<<20 - 1: "1020 KB", 5 << 19: "2.5 MB",
		1<<50 - 1: "1020 TB", 1 << 50: "1 PB",
	} {
		if got := limit.Label(); got != want {
			t.Errorf("%d bytes: got %q, want %q", limit, got, want)
		}
	}
	for value, want := range map[string]AttachmentLimit{"": 1 << 20, "1048576": 1 << 20, "2048b": 2048, "314kb": 314 << 10, "25MB": 25 << 20, " 1.5 Gb ": 3 << 29, "1TB": 1 << 40, "0": 0, "0.0000 KB": 0, "1.999999999999999999999": 1} {
		if got, err := AttachmentSize(value); err != nil || got != want {
			t.Errorf("%q: got %d %v want %d", value, got, err, want)
		}
	}
	for _, value := range []string{"0.5", "-1", "MB", "1e2", "25 megabytes", "999999999999TB"} {
		if _, err := AttachmentSize(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestMessageFileParts(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	data := bytes.Repeat([]byte("abcdefg"), partSize/3)
	d := Draft{File: upload("data", data), Limit: int64(len(data) - 1)}
	render := func(Post) ([]byte, error) { return []byte("append"), nil }
	if _, err := d.Publish(ctx, store, 1, 1, render); !errors.Is(err, ErrBody) {
		t.Fatal(err)
	}
	d.Limit = 0
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER reject BEFORE INSERT ON message_file_parts WHEN new.position=1 BEGIN SELECT raise(ABORT,'offline'); END")
	if _, err := d.Publish(ctx, store, 1, 1, render); err == nil {
		t.Fatal("second part accepted")
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM message_file_parts)+(SELECT count(*) FROM message_files)+(SELECT count(*) FROM messages)").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	exec("DROP TRIGGER reject")
	if _, err := d.Publish(ctx, store, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	author := MessageRef{Viewer: accounts.Viewer{UserID: 1}, Room: 1, ID: 1}
	if _, err := author.Update(ctx, store, Draft{Body: "new caption", Limit: 1}, render); err != nil {
		t.Fatalf("lower upload limit blocked caption edit: %v", err)
	}
	ref := MessageRef{Viewer: accounts.Viewer{UserID: 2}, Room: 1, ID: 1}
	_, src, err := ref.Attachment("").File(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(src)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal(len(got), err)
	}
	if _, err := src.Seek(partSize-3, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	var span [7]byte
	if _, err := io.ReadFull(src, span[:]); err != nil || !bytes.Equal(span[:], data[partSize-3:partSize+4]) {
		t.Fatal(span, err)
	}
	exec("DELETE FROM memberships WHERE room_id=1 AND user_id=2")
	if _, err := src.Seek(2*partSize, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, err := src.Read(span[:]); n != 0 || !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(n, err)
	}
}

func TestAttachmentEditRollback(t *testing.T) {
	t.Parallel()
	for step, fault := range map[string]string{
		"chunk":   "CREATE TRIGGER reject BEFORE UPDATE ON message_file_parts BEGIN SELECT RAISE(ABORT,'offline'); END",
		"caption": "CREATE TRIGGER reject BEFORE UPDATE OF body ON messages BEGIN SELECT RAISE(ABORT,'offline'); END",
		// Only the explicit reindex writes to the temporary table. Inspect
		// the real FTS index through main after the failed edit.
		"search": "CREATE TEMP TABLE message_search_index(body TEXT CONSTRAINT offline CHECK(0))",
	} {
		t.Run(step, func(t *testing.T) {
			db, _ := presenceDB(t)
			records := sqlite.Wrap(db)
			store := events.Store{DB: records}
			db.SetMaxOpenConns(1)
			ctx := t.Context()
			original := Draft{Body: "Original", File: upload("old.txt", []byte("old"))}
			if _, err := original.Publish(ctx, store, 1, 1, func(Post) ([]byte, error) { return []byte("append"), nil }); err != nil {
				t.Fatal(err)
			}
			before, err := MessageFiles.Find(ctx, records, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, execErr := db.ExecContext(t.Context(), fault); execErr != nil {
				t.Fatal(execErr)
			}
			author := MessageRef{Viewer: accounts.Viewer{UserID: 1}, Room: 1, ID: 1}
			edit := Draft{Body: "Changed", File: upload("new.txt", []byte("new"))}
			_, err = author.Update(ctx, store, edit, func(Post) ([]byte, error) {
				t.Fatal("rendered failed edit")
				return nil, nil
			})
			if err == nil || !strings.Contains(err.Error(), "offline") {
				t.Fatalf("expected injected failure, got %v", err)
			}
			var body, name, id, data, indexed string
			err = db.QueryRowContext(t.Context(), `SELECT m.body,f.filename,f.file_id,p.data,i.body FROM messages m
 JOIN message_files f ON f.message_id=m.id JOIN message_file_parts p ON p.message_id=m.id
 JOIN main.message_search_index i ON i.rowid=m.id WHERE m.id=1`).Scan(&body, &name, &id, &data, &indexed)
			if err != nil || body != "Original" || name != "old.txt" || id != before.FileID || data != "old" || indexed != "Original" {
				t.Fatalf("after rollback: %q %q same identity=%t %q %q %v", body, name, id == before.FileID, data, indexed, err)
			}
		})
	}
}

func TestAttachmentProbe(t *testing.T) {
	t.Parallel()
	// A non-image needs only the signature before storage, even if the
	// client claims it is an image. Fail reads past the first 512 bytes.
	f := upload("clip.png", append([]byte("ID3"), make([]byte, 509)...))
	f.DeclaredType = "image/png"
	f.Size = 8 << 20
	d := Draft{File: f}
	if file, err := d.attachment(); err != nil || file.MediaType != "audio/mpeg" || file.Preview != nil {
		t.Fatal(file, err)
	}
	f.File = memoryFile{bytes.NewReader([]byte("ID3"))}
	if _, err := d.attachment(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestAttachmentPartReuse(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, room, _ := webhookRoom(t, "https://example.org/hook")
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	render := func(p Post) ([]byte, error) { return []byte(p.FileID), nil }
	data := bytes.Repeat([]byte("a"), partSize+1)
	first, err := (Draft{File: upload("first.txt", data)}).Publish(ctx, store, room, 1, render)
	if err != nil {
		t.Fatal(err)
	}
	if pending, err := WebhookDeliveries.Exists(ctx, records); err != nil || !pending {
		t.Fatal("missing original delivery", err)
	}
	// All replacements share part zero. A delete followed by an insert
	// would also invalidate this check, even if the final bytes match.
	if _, err := db.ExecContext(t.Context(), `
CREATE TRIGGER no_delete BEFORE DELETE ON message_file_parts WHEN old.position=0
BEGIN SELECT raise(ABORT,'deleted identical part'); END;
CREATE TRIGGER no_update BEFORE UPDATE ON message_file_parts WHEN old.position=0
BEGIN SELECT raise(ABORT,'rewrote identical part'); END;`); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Viewer: accounts.Viewer{UserID: 1}, Room: room, ID: 1}
	replace := func(data []byte) {
		t.Helper()
		next, err := ref.Update(ctx, store, Draft{File: upload("second.txt", data)}, render)
		if err != nil || len(next) != 32 || bytes.Equal(first, next) {
			t.Fatal("replacement identity", string(next), err)
		}
		first = next
		name, src, err := ref.Attachment(string(next)).File(ctx, records)
		if err != nil || name != "second.txt" {
			t.Fatal(name, err)
		}
		got, err := io.ReadAll(src)
		if err != nil || !bytes.Equal(data, got) {
			t.Fatal("replacement bytes", len(got), err)
		}
	}
	replace(data)
	if pending, err := WebhookDeliveries.Exists(ctx, records); err != nil || pending {
		t.Fatal("delivery survived replacement", err)
	}
	data[partSize] = 'b'
	replace(data)
	replace(data[:partSize])
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM message_file_parts").Scan(&count); err != nil || count != 1 {
		t.Fatal("trailing parts", count, err)
	}
}
