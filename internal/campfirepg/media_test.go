package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/internal/testcases"
)

const attachmentField = "message[attachment]"

func TestRichMessageText(t *testing.T) {
	ctx, db := t.Context(), database(t)
	b, _ := installed(t, db)
	const path = "/rooms/1/messages"
	const body = "<blockquote><p>Plan <b>ahead</b></p></blockquote><ol><li>Review<ul><li>Ship</li></ul></li></ol>"
	const plain = "“Plan ahead”\n\n1. Review\n  • Ship"
	form := url.Values{"message[format]": {"html"}, "message[body]": {"<section>" + body + "</section>"}}
	expect(t, b.request(path, form, nil), 302, "/rooms/1")
	msg, err := chat.Messages.Find(ctx, db, 1)
	check(t, err)
	if msg.Body != plain || msg.BodyHtml != body || msg.Formatted().Text != plain {
		t.Fatal(msg.Body, msg.BodyHtml, msg.Formatted().Text)
	}
	expect(t, b.request(path+"?q=plan+ship", nil, nil), 200, "")
	form.Set("_method", "PATCH")
	form.Set("message[body]", "<figure><figcaption>Delivered</figcaption></figure>")
	expect(t, b.request(path+"/1", form, nil), 302, path+"/1")
	msg, err = chat.Messages.Find(ctx, db, 1)
	check(t, err)
	if msg.Body != "[Delivered]" || msg.Formatted().Text != msg.Body {
		t.Fatal(msg.Body, msg.Formatted().Text)
	}
	expect(t, b.request(path+"?q=plan+ship", nil, nil), 204, "")
	expect(t, b.request(path+"?q=delivered", nil, nil), 200, "")
}

func TestRailsAttachmentOrientation(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := database(t)
	b, _ := installed(t, db)
	const path = "/rooms/1/messages"
	raw, err := os.ReadFile(root + "/activestorage/test/fixtures/files/racecar_rotated.jpg")
	check(t, err)
	expect(t, b.requestFile(path, url.Values{}, attachmentField, "phone.jpg", raw), 302, "/rooms/1")
	verify := func() {
		t.Helper()
		thumb := b.request(path+"/1/preview", nil, nil)
		expect(t, thumb, 200, "")
		cfg, err := png.DecodeConfig(thumb.Body)
		if err != nil || cfg.Width != 533 || cfg.Height != 800 {
			t.Fatalf("preview %v %v", cfg, err)
		}
		original := b.request(path+"/1/attachment", nil, nil)
		expect(t, original, 200, "")
		if !bytes.Equal(raw, original.Body.Bytes()) {
			t.Fatal("changed original")
		}
	}
	verify()
	// Re-uploading the same original must replace a stale stored preview.
	_, err = db.Exec(t.Context(), "UPDATE message_files SET preview='old' WHERE message_id=1")
	check(t, err)
	expect(t, b.requestFile(path+"/1", url.Values{"_method": {"PATCH"}}, attachmentField, "phone.jpg", raw), 302, path+"/1")
	verify()
}

func TestMediaTrace(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	b, _ := installed(t, db)
	const path = "/rooms/1/messages"
	var pic bytes.Buffer
	check(t, jpeg.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 300, 200)), nil))
	data := url.Values{"message[format]": {"html"}, "message[body]": {"<p>Fish &amp; <strong>chips</strong></p>"}}
	expect(t, b.requestFile(path, data, attachmentField, "moon.jpg", pic.Bytes()), 302, "/rooms/1")
	m, err := chat.Messages.Find(ctx, db, 1)
	check(t, err)
	thumb := b.request(path+"/1/preview", nil, nil)
	expect(t, thumb, 200, "")
	_, err = png.Decode(thumb.Body)
	check(t, err)
	display := b.request(path+"/1", nil, nil)
	expect(t, display, 200, "")
	type trace struct {
		Text, Filename, Fallback        string
		Bold, Preview, Indexed, Removed bool
	}
	var want trace
	got := trace{Text: m.Body, Filename: m.Filename, Preview: m.HasPreview, Bold: strings.Contains(display.Body.String(), "<strong>chips</strong>")}
	data.Set("_method", "PATCH")
	data.Set("message[body]", "")
	expect(t, b.request(path+"/1", data, nil), 302, path+"/1")
	m, err = chat.Messages.Find(ctx, db, 1)
	check(t, err)
	got.Fallback = m.PlainText()
	got.Indexed = b.request(path+"?q=moon", nil, nil).Code == 200
	expect(t, b.request(path+"/1", url.Values{"_method": {"DELETE"}}, nil), 302, "/rooms/1")
	got.Removed = b.request(path+"/1/attachment", nil, nil).Code == 404
	count, err := chat.MessageFiles.Count(ctx, db)
	check(t, err)
	if count != 0 {
		t.Fatal("orphaned file")
	}
	raw, err := os.ReadFile("testdata/media.json")
	check(t, err)
	check(t, json.Unmarshal(raw, &want))
	if got != want {
		t.Fatalf("Go %+v, Rails %+v", got, want)
	}
}

func TestFileAccess(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, join := installed(t, db)
	b := newBrowser(web.Routes(db))
	expect(t, b.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[email_address]", "bea@example.org")
	expect(t, b.request(join, data, nil), 302, "/")
	const path = "/rooms/1/messages"
	const file = path + "/1/attachment"
	const thumb = path + "/1/preview"
	var pic bytes.Buffer
	check(t, png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 20, 20))))
	expect(t, admin.requestFile(path, url.Values{}, attachmentField, "photo.png", pic.Bytes()), 302, "/rooms/1")
	expect(t, newBrowser(web.Routes(db)).request(file, nil, nil), 302, "/session/new")
	expect(t, b.request(thumb, nil, nil), 200, "")
	expect(t, b.request("/rooms/2/messages/1/attachment", nil, nil), 404, "")
	res := b.request(file, nil, nil)
	expect(t, res, 200, "")
	if !bytes.Equal(res.Body.Bytes(), pic.Bytes()) || res.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(res.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal("download mismatch")
	}
	var revision int64
	check(t, db.QueryRow(t.Context(), "SELECT (extract(epoch FROM updated_at)*1000000)::bigint FROM messages WHERE id=1").Scan(&revision))
	version := fmt.Sprintf("?revision=%d", revision)
	original := b.request(file+version, nil, nil)
	expect(t, original, 200, "")
	if original.Header().Get("X-File-Type") != "image/png" || !bytes.Equal(original.Body.Bytes(), pic.Bytes()) {
		t.Fatal("wrong original for sharing")
	}
	edit := url.Values{"_method": {"PATCH"}, "room[name]": {"Secret"}, "user_ids[]": {"1"}}
	expect(t, admin.request("/rooms/closeds/1", edit, nil), 302, "/rooms/1")
	for _, endpoint := range []string{file, thumb, path + "/1/reference", thumb + "?file=1"} {
		expect(t, b.request(endpoint, nil, nil), 404, "")
	}
	change := url.Values{"_method": {"PATCH"}, "message[format]": {"html"}, "message[body]": {`<a href="javascript:bad()">safe</a><script>bad()</script>`}}
	expect(t, admin.requestFile(path+"/1", change, attachmentField, "broken.png", []byte("broken")), 302, path+"/1")
	expect(t, admin.request(file+version, nil, nil), 404, "")
	expect(t, admin.request(thumb, nil, nil), 404, "")
	if admin.request(file, nil, nil).Body.String() != "broken" {
		t.Fatal("broken image discarded")
	}
	form := admin.request(path+"/1/edit", nil, nil)
	expect(t, form, 200, "")
	if strings.Contains(form.Body.String(), "bad()") {
		t.Fatal("unsafe edit markup")
	}
	change.Set("message[remove_attachment]", "1")
	expect(t, admin.request(path+"/1", change, nil), 302, path+"/1")
	expect(t, admin.request(file, nil, nil), 404, "")
}

func TestFileLimitAndRollback(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	admin, _ := installed(t, db)
	const path = "/rooms/1/messages"
	blob := make([]byte, chat.MaxFileSize+1)
	expect(t, admin.requestFile(path, url.Values{}, attachmentField, "big.bin", blob), 422, "")
	for _, values := range [][]string{{""}, {"text"}} {
		form := url.Values{attachmentField: values, "message[body]": {"must not persist"}}
		expect(t, admin.requestFile(path, form, attachmentField, "mixed.bin", []byte("file")), 422, "")
	}
	for _, body := range []string{strings.Repeat("x", 32769), strings.Repeat("<section>", 101) + "deep"} {
		form := url.Values{"message[format]": {"html"}, "message[body]": {body}}
		expect(t, admin.requestFile(path, form, attachmentField, "rejected.bin", []byte("file")), 422, "")
	}
	if n, err := chat.Messages.Count(ctx, db); err != nil || n != 0 {
		t.Fatal("rejected message persisted", n, err)
	}
	if n, err := chat.MessageFiles.Count(ctx, db); err != nil || n != 0 {
		t.Fatal("rejected file persisted", n, err)
	}
	expect(t, admin.requestFile(path, url.Values{}, attachmentField, "limit.bin", blob[:chat.MaxFileSize]), 302, "/rooms/1")
	_, err := db.Exec(ctx, "ALTER TABLE message_files ADD CONSTRAINT fail_file CHECK (false) NOT VALID")
	check(t, err)
	u := chat.User{ID: 1}
	post := chat.Post{Body: "revised", File: &chat.Upload{Filename: "other", Data: []byte("other")}}
	if err := u.ReviseMessage(ctx, db, 1, 1, post); err == nil {
		t.Fatal("expected replacement failure")
	}
	if _, err := u.Post(ctx, db, 1, post); err == nil {
		t.Fatal("expected create failure")
	}
	room, err := chat.Rooms.Find(ctx, db, 1)
	check(t, err)
	m, err := chat.Messages.Find(ctx, db, 1)
	check(t, err)
	if room.MessagesCount != 1 || m.Filename != "limit.bin" || m.Body != "" {
		t.Fatal("partial write")
	}
}

func TestIdenticalAttachmentDoesNotRewriteFile(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	u := chat.User{ID: 1}
	post := chat.Post{File: &chat.Upload{Filename: "note.txt", Data: []byte("first")}}
	m, err := u.Post(ctx, db, 1, post)
	check(t, err)
	revision := func() string {
		var xid string
		check(t, db.QueryRow(ctx, "SELECT xmin::text FROM message_files WHERE message_id=$1", m.ID).Scan(&xid))
		return xid
	}
	original := revision()
	post.File.Filename = "renamed.txt"
	check(t, u.ReviseMessage(ctx, db, 1, m.ID, post))
	if revision() != original {
		t.Fatal("unchanged bytes rewritten")
	}
	file, err := u.Attachment(ctx, db, 1, m.ID, false)
	check(t, err)
	data, err := io.ReadAll(file)
	check(t, err)
	if file.Filename != "renamed.txt" || string(data) != "first" {
		t.Fatal(file)
	}
	post.File.Data = []byte("second")
	check(t, u.ReviseMessage(ctx, db, 1, m.ID, post))
	if revision() == original {
		t.Fatal("changed bytes skipped")
	}
}

func TestAudioRanges(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, join := installed(t, db)
	member := newBrowser(web.Routes(db))
	expect(t, member.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[email_address]", "listener@example.org")
	expect(t, member.request(join, data, nil), 302, "/")
	tone, err := os.ReadFile("testdata/tone.mp3")
	check(t, err)
	expect(t, admin.requestFile("/rooms/1/messages", url.Values{}, attachmentField, "tone.mp3", tone), 302, "/rooms/1")
	get := func(span string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/rooms/1/messages/1/attachment?v=1", nil)
		r.Header.Set("Range", span)
		for _, c := range member.cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		member.handler.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		span       string
		start, end int
	}{
		{"bytes=5-9", 5, 10},
		{"bytes=-32", len(tone) - 32, len(tone)},
		{"bytes=512-", 512, len(tone)},
	} {
		w := get(tc.span)
		expect(t, w, 206, "")
		want := fmt.Sprintf("bytes %d-%d/%d", tc.start, tc.end-1, len(tone))
		h := w.Header()
		if h.Get("Content-Range") != want || h.Get("Accept-Ranges") != "bytes" || !bytes.Equal(w.Body.Bytes(), tone[tc.start:tc.end]) {
			t.Fatal(tc.span, h)
		}
		if h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment;") || h.Get("Cache-Control") != "no-store" {
			t.Fatal(h)
		}
	}
	for _, span := range []string{"bytes=", "bytes=-0", "bytes=-000", "bytes=999999-"} {
		if w := get(span); w.Code != 416 {
			t.Errorf("range %q returned %d", span, w.Code)
		}
	}
	expect(t, get("bytes=0-1,4-5"), 416, "")
	edit := url.Values{"_method": {"PATCH"}, "room[name]": {"Secret"}, "user_ids[]": {"1"}}
	expect(t, admin.request("/rooms/closeds/1", edit, nil), 302, "/rooms/1")
	expect(t, get("bytes=5-9"), 404, "")
}

func TestWideImageDownload(t *testing.T) {
	t.Parallel()
	db := database(t)
	admin, _ := installed(t, db)
	var pic bytes.Buffer
	check(t, png.Encode(&pic, image.NewRGBA64(image.Rect(0, 0, 16385, 1))))
	const path = "/rooms/1/messages"
	expect(t, admin.requestFile(path, url.Values{}, attachmentField, "banner.png", pic.Bytes()), 302, "/rooms/1")
	expect(t, admin.request(path+"/1/preview", nil, nil), 404, "")
	original := admin.request(path+"/1/attachment", nil, nil)
	expect(t, original, 200, "")
	if !bytes.Equal(original.Body.Bytes(), pic.Bytes()) {
		t.Fatal("download changed")
	}
}

// Act after the first response bytes leave the handler. The next PostgreSQL
// read must see the committed change without relying on a timer or socket speed.
type afterPrefix struct {
	*httptest.ResponseRecorder
	change func()
}

func (w *afterPrefix) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if n > 0 && w.change != nil {
		w.change()
		w.change = nil
	}
	return n, err
}

func TestAttachmentStream(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	b, _ := installed(t, db)
	const path = "/rooms/1/messages/1/attachment"
	data := make([]byte, 2200001)
	for i := range data {
		data[i] = byte(i*23 + i/257)
	}
	expect(t, b.requestFile("/rooms/1/messages", url.Values{}, attachmentField, "file.bin", data), 302, "/rooms/1")
	get := func(w http.ResponseWriter, span string) {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if span != "" {
			r.Header.Set("Range", span)
		}
		r.AddCookie(b.cookies["session_token"])
		b.handler.ServeHTTP(w, r)
	}
	full := httptest.NewRecorder()
	get(full, "")
	expect(t, full, 200, "")
	if !bytes.Equal(full.Body.Bytes(), data) {
		t.Fatal("changed bytes across chunks", full.Body.Len())
	}
	partial := httptest.NewRecorder()
	get(partial, "bytes=1301213-1301217")
	expect(t, partial, 206, "")
	if !bytes.Equal(partial.Body.Bytes(), data[1301213:1301218]) {
		t.Fatal("wrong partial body", partial.Body.Bytes())
	}

	for _, tc := range []struct{ name, sql string }{
		{"rejoin", `DELETE FROM memberships WHERE user_id=1 AND room_id=1;
    INSERT INTO memberships(room_id,user_id) VALUES(1,1)`},
		{"replacement", `UPDATE message_files SET original=set_byte(original,600000,17) WHERE message_id=1`},
		{"purge", `DELETE FROM messages WHERE id=1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &afterPrefix{httptest.NewRecorder(), func() {
				if db.Stat().AcquiredConns() != 0 {
					t.Fatal("connection held during write")
				}
				_, err := db.Exec(ctx, tc.sql)
				check(t, err)
			}}
			defer func() {
				if v := recover(); v != http.ErrAbortHandler {
					t.Fatalf("abort = %v, wrote %d bytes", v, w.Body.Len())
				}
				if w.Code != 200 || w.Body.Len() != 512 || !bytes.Equal(w.Body.Bytes(), data[:512]) {
					t.Fatal(w.Code, w.Body.Len())
				}
				if tc.name == "purge" {
					expect(t, b.request(path, nil, nil), 404, "")
					n, err := chat.MessageFiles.Count(ctx, db)
					check(t, err)
					if n != 0 {
						t.Fatal("orphan after purge", n)
					}
				}
			}()
			get(w, "")
		})
	}
}

func TestAttachmentAbandonedUpload(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(ctx)
	u := chat.User{ID: 1}
	m, err := u.Post(ctx, tx, 1, chat.Post{File: &chat.Upload{Filename: "draft.txt", Data: []byte("draft")}})
	check(t, err)
	if _, err := u.Attachment(ctx, tx, 1, m.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Attachment(ctx, db, 1, m.ID, false); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("uncommitted upload visible", err)
	}
	check(t, tx.Rollback(ctx))
	var messages, files, pending int
	check(t, db.QueryRow(ctx, `SELECT (SELECT count(*) FROM messages),(SELECT count(*) FROM message_files),(SELECT count(*) FROM grail_jobs.pending)`).Scan(&messages, &files, &pending))
	if messages != 0 || files != 0 || pending != 0 {
		t.Fatal(messages, files, pending)
	}
}

func TestMessageScalarFields(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	b, _ := installed(t, db)
	const path = "/rooms/1/messages"
	expect(t, b.requestFile(path, url.Values{"message[body]": {"original"}}, attachmentField, "note.txt", []byte("old")), 302, "/rooms/1")
	snapshot := func() [5]int64 {
		var state [5]int64
		check(t, db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM messages),
 (SELECT count(*) FROM messages WHERE body='original' AND filename='note.txt'),
 (SELECT count(*) FROM message_files WHERE original='old'::bytea),
 (SELECT count(*) FROM grail_jobs.pending),
 (SELECT count(*) FROM grail_cable.messages)`).Scan(&state[0], &state[1], &state[2], &state[3], &state[4]))
		return state
	}
	before := snapshot()
	for _, target := range []string{path, path + "/1"} {
		for _, field := range []string{"message[body]", "message[format]", "message[client_message_id]", "message[remove_attachment]"} {
			values := url.Values{
				"message[body]":              {"<b>changed</b>"},
				"message[format]":            {"html"},
				"message[client_message_id]": {"first"},
				"message[remove_attachment]": {"0"},
			}
			if target != path {
				values.Set("_method", "PATCH")
				values.Set("message[remove_attachment]", "1")
			}
			reject := func(kind string, res *httptest.ResponseRecorder) {
				if res.Code != 400 || res.Header().Get("Location") != "" || strings.Contains(res.Body.String(), "changed") {
					t.Errorf("%s %s %s: got %d %q", target, field, kind, res.Code, res.Body)
				}
			}
			reject("file", b.requestFile(target, values, field, "extra.txt", []byte("extra")))
			values.Add(field, "0")
			reject("repeated", b.request(target, values, nil))
			values.Del(field)
			reject("file only", b.requestFile(target, values, field, "extra.txt", []byte("extra")))
		}
	}
	if after := snapshot(); after != before {
		t.Fatalf("ambiguous messages changed state from %v to %v", before, after)
	}
}

func TestFileQuote(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	b, _ := installed(t, db)
	const path = "/rooms/1/messages"
	const source = path + "/1"
	var pic bytes.Buffer
	check(t, png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 20, 20))))
	expect(t, b.requestFile(path, url.Values{}, attachmentField, "tea & cake.png", pic.Bytes()), 302, "/rooms/1")
	expect(t, b.request(source+"/reference?revision=1", nil, nil), 404, "")
	reference := b.request(source+"/reference", nil, nil)
	expect(t, reference, 200, "")
	var ref struct{ SGID, Label string }
	check(t, json.Unmarshal(reference.Body.Bytes(), &ref))
	if ref.SGID == "" || ref.Label != "[tea & cake.png]" {
		t.Fatal(ref)
	}
	figure := `<figure data-trix-attachment='{"sgid":"` + ref.SGID + `","caption":"spoof","url":"spoof"}'>fake</figure>`
	form := url.Values{"message[body]": {figure}, "message[format]": {"html"}}
	expect(t, b.request(path, form, nil), 302, "/rooms/1")
	row, err := chat.Messages.Find(ctx, db, 2)
	check(t, err)
	if row.Body != "#" || row.BodyHtml != `<action-text-attachment sgid="`+ref.SGID+`"></action-text-attachment>` {
		t.Fatal(row)
	}
	// A member of both rooms cannot carry an upload across them.
	_, err = db.Exec(ctx, `INSERT INTO rooms(creator_id,name,kind) VALUES(1,'Other','closed');
 INSERT INTO memberships(room_id,user_id) VALUES(2,1)`)
	check(t, err)
	expect(t, b.request("/rooms/2/messages", form, nil), 302, "/rooms/2")
	other, err := chat.Messages.Find(ctx, db, 3)
	check(t, err)
	if other.BodyHtml != chat.Unavailable || other.Body != chat.Unavailable {
		t.Fatal(other)
	}
	var fileID string
	check(t, db.QueryRow(ctx, "SELECT file_id::text FROM message_files WHERE message_id=1").Scan(&fileID))
	preview := source + "/preview?file=" + fileID
	checkQuote := func(visible bool) {
		t.Helper()
		for _, suffix := range []string{"", "/edit"} {
			res := b.request(path+"/2"+suffix, nil, nil)
			expect(t, res, 200, "")
			body := res.Body.String()
			if strings.Contains(body, "spoof") || strings.Contains(body, "tea &amp; cake.png") != visible || strings.Contains(body, ref.SGID) != (visible && suffix != "") || strings.Contains(body, preview) != (visible && suffix == "") || strings.Contains(body, "[unavailable]") == visible {
				t.Fatalf("incorrect quote at %s visible=%t: %s", suffix, visible, body)
			}
		}
	}
	checkQuote(true)
	expect(t, b.request(preview, nil, nil), 200, "")
	expect(t, b.request(preview+"&file=1", nil, nil), 404, "")
	change := url.Values{"_method": {"PATCH"}}
	expect(t, b.requestFile(source, change, attachmentField, "tea & cake.png", pic.Bytes()), 302, source)
	checkQuote(true)
	// Only the reply appears on this page. Its own row never changes.
	const replies = path + "?after=1"
	page := b.timeline(t, replies, "", 200)
	tag := page.Header().Get("ETag")
	if tag == "" || !strings.Contains(page.Body.String(), preview) || strings.Contains(page.Body.String(), `id="message-1"`) {
		t.Fatal("expected the isolated quote")
	}
	b.timeline(t, replies, tag, 304)
	pic.Reset()
	check(t, png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 21, 20))))
	expect(t, b.requestFile(source, change, attachmentField, "new.png", pic.Bytes()), 302, source)
	expect(t, b.request(preview, nil, nil), 404, "")
	checkQuote(false)
	if page := b.timeline(t, replies, tag, 200); !strings.Contains(page.Body.String(), chat.Unavailable) || strings.Contains(page.Body.String(), preview) {
		t.Fatal("reused a stale file preview")
	}
	// Deleting the source must not strand a live reference in a stale form.
	expect(t, b.request(source, url.Values{"_method": {"DELETE"}}, nil), 302, "/rooms/1")
	expect(t, b.request(source+"/reference", nil, nil), 404, "")
	checkQuote(false)
	form.Set("_method", "PATCH")
	expect(t, b.request(path+"/2", form, nil), 302, path+"/2")
	row, err = chat.Messages.Find(ctx, db, 2)
	check(t, err)
	if row.BodyHtml != chat.Unavailable || row.Body != chat.Unavailable {
		t.Fatal(row)
	}
}
