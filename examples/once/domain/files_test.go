package domain

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"testing"
)

func TestMessageMediaType(t *testing.T) {
	const webm = "\x1a\x45\xdf\xa3"
	const mp4 = "\x00\x00\x00\x14ftypisom\x00\x00\x00\x00mp42"
	for _, tc := range []struct{ prefix, declared, want string }{
		{"<script>alert(1)</script>", "audio/mp4", "text/html"},
		{"ID3", "video/webm", "audio/mpeg"},
		{webm, "audio/webm; codecs=opus", "audio/webm"},
		{webm, "audio/mp4", "video/webm"},
		{mp4, "audio/mp4", "audio/mp4"},
		{mp4, "audio/webm", "video/mp4"},
		{"OggS\x00", "audio/ogg", "audio/ogg"},
		{"OggS\x00", "video/ogg", "video/ogg"},
		{"\x00\x00\x00\x14ftypqt  ", "", "video/quicktime"},
		{"\x00\x00\x00\x14ftypM4A ", "", "audio/mp4"},
		{"\x00\x00\x00\x14ftypM4A", "audio/mp4", "application/octet-stream"},
	} {
		if got := mediaType([]byte(tc.prefix), tc.declared); got != tc.want {
			t.Errorf("%q declared %q: got %q, want %q", tc.prefix, tc.declared, got, tc.want)
		}
	}
}

func TestAttachmentSize(t *testing.T) {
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
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	data := bytes.Repeat([]byte("abcdefg"), partSize/3)
	d := Draft{Filename: "data", File: bytes.NewReader(data), Size: int64(len(data)), Limit: int64(len(data) - 1)}
	render := func(Post) ([]byte, error) { return []byte("append"), nil }
	if _, err := d.Publish(ctx, db, 1, 1, render); !errors.Is(err, ErrBody) {
		t.Fatal(err)
	}
	d.Limit = 0
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER reject BEFORE INSERT ON message_file_parts WHEN new.position=1 BEGIN SELECT raise(ABORT,'offline'); END")
	if _, err := d.Publish(ctx, db, 1, 1, render); err == nil {
		t.Fatal("second part accepted")
	}
	var n int
	if err := db.QueryRow("SELECT (SELECT count(*) FROM message_file_parts)+(SELECT count(*) FROM message_files)+(SELECT count(*) FROM messages)").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	exec("DROP TRIGGER reject")
	if _, err := d.Publish(ctx, db, 1, 1, render); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Viewer: 2, Room: 1, ID: 1}
	_, src, err := ref.File(ctx, db)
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
