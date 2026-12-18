package chat

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
)

func TestInlineFileSize(t *testing.T) {
	for size, want := range map[int64]string{
		0: "0 Bytes", 1: "1 Byte", 1023: "1023 Bytes", 1024: "1 KB",
		1280: "1.25 KB", 12800: "12.5 KB", 12928: "12.6 KB",
		1048575: "1020 KB", 1048576: "1 MB", 1e9: "954 MB", 1 << 60: "1 EB",
	} {
		if got := fileSize(size); got != want {
			t.Errorf("%d: got %s, want %s", size, got, want)
		}
	}
}

// Existing rich text can contain a signed file even though the composer
// only creates standalone uploads.
func fileToken(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	keys, err := attachmentSigners(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := keys.file.Sign(id, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return "file." + token
}

func TestQuotedFileIdentity(t *testing.T) {
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO rooms(name,type,creator_id) VALUES('Other','Rooms::Closed',1);
 INSERT INTO memberships(room_id,user_id) VALUES(2,1)`)
	data, err := os.ReadFile("../web/assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	var file string
	image := Draft{File: upload("image.png", data)}
	if _, err := image.Publish(ctx, db, 1, 1, func(p Post) ([]byte, error) {
		file = p.FileID
		return []byte("image"), nil
	}); err != nil || len(file) != 32 {
		t.Fatal(file, err)
	}
	ref := MessageRef{Viewer: accounts.Viewer{UserID: 2}, Room: 1, ID: 1}
	token := fileToken(t, db, file)
	render := func(p Post) ([]byte, error) { return []byte(p.Body.HTML), nil }
	body := `<blockquote><action-text-attachment sgid="` + token + `" content="forged"></action-text-attachment></blockquote>`
	inline := `<div>Here: <action-text-attachment sgid="` + token + `"></action-text-attachment></div>`
	bodies, err := messageBodies(ctx, db, 1, []string{inline + body}, "")
	if err != nil {
		t.Fatal(err)
	}
	before, quoted, ok := strings.Cut(string(bodies[0].content.HTML), "<blockquote>")
	if !ok || !strings.Contains(before, `<span class="attachment__name">image.png</span>`) ||
		strings.Contains(before, "<img") || strings.Contains(quoted, "<img") ||
		!strings.Contains(quoted, `<span class="attachment__name">image.png</span>`) {
		t.Fatal(before, quoted)
	}
	for _, tc := range []struct {
		room  int64
		input string
	}{{2, body}, {1, strings.Replace(body, token, token+"x", 1)}} {
		if _, err := (Draft{Body: tc.input}).Publish(ctx, db, tc.room, 1, render); !errors.Is(err, ErrBody) {
			t.Fatal(tc.room, err)
		}
	}
	live, err := (Draft{Body: body}).Publish(ctx, db, 1, 1, render)
	if err != nil || strings.Contains(string(live), "attachment?") || !strings.Contains(string(live), "image.png") || strings.Contains(string(live), "forged") || strings.Contains(string(live), token) {
		t.Fatal(string(live), err)
	}
	reply := MessageRef{Viewer: accounts.Viewer{UserID: 1}, Room: 1, ID: 2}
	saved, err := Messages.Find(ctx, db, 2)
	if err != nil || strings.Contains(saved.Body, "image.png") || !strings.Contains(saved.Body, token) {
		t.Fatal(saved, err)
	}
	exec("UPDATE message_files SET filename='<i>renamed.png' WHERE message_id=1")
	detail, err := reply.displayAndEditor(ctx, db)
	if err != nil || !strings.Contains(detail.Editor, token) || !strings.Contains(string(detail.Post.Body.HTML), "&lt;i&gt;renamed.png") {
		t.Fatal(detail, err)
	}
	exec("DELETE FROM memberships WHERE user_id=2 AND room_id=1")
	if _, _, err := ref.Attachment(file).File(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := ref.Attachment(file).Preview(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	ref.Viewer.UserID = 1
	if _, err := ref.Attachment(file).Preview(ctx, db); err != nil {
		t.Fatal(err)
	}
	// A new upload gets a new identity even when only the filename differs.
	replacement := Draft{File: upload("eclipse.png", data)}
	if _, err := ref.Update(ctx, db, replacement, render); err != nil {
		t.Fatal(err)
	}
	current, err := ref.Find(ctx, db)
	if err != nil || current.Post.FileID == file || !current.Post.HasPreview {
		t.Fatal("replacement", current.Post.FileID, err)
	}
	if _, err := ref.Attachment(current.Post.FileID).Preview(ctx, db); err != nil {
		t.Fatal("replacement preview", err)
	}
	for query, want := range map[string]int{"renamed": 0, "eclipse": 1} {
		hits, err := SearchMessages(ctx, db, 1, query, "")
		if err != nil || len(hits) != want {
			t.Fatalf("search %q: got %d hits, want %d: %v", query, len(hits), want, err)
		}
	}
	if _, err := ref.Attachment(file).Preview(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("stale preview", err)
	}
	if _, _, err := ref.Attachment(file).File(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("stale download", err)
	}
	if _, err := reply.Update(ctx, db, Draft{Body: body}, render); !errors.Is(err, ErrBody) {
		t.Fatal("stale editor", err)
	}
	for _, query := range []string{"", "DELETE FROM messages WHERE id=1"} {
		if query != "" {
			exec(query)
		}
		detail, err := reply.displayAndEditor(ctx, db)
		if err != nil || !strings.Contains(detail.Post.Body.Text, "[file unavailable]") || strings.Contains(detail.Editor, token) || strings.Contains(string(detail.Post.Body.HTML), "img") {
			t.Fatal(detail, err)
		}
	}
}
