package web_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestOptionalAttachment(t *testing.T) {
	t.Parallel()
	db, ada, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, ada)
	fields := url.Values{"authenticity_token": {author.GetToken("/rooms/1")}, "message[body]": {"Text without a file"}}
	empty := webtest.File{Field: "message[attachment]"}
	post := func(status int, files ...webtest.File) {
		t.Helper()
		author.Do(webtest.Multipart(t, "/rooms/1/messages", fields, files...), status)
	}
	post(400, empty, empty)
	post(400, empty, webtest.File{Field: empty.Field, Name: "note.txt", Data: []byte("unexpected")})
	post(303, empty)
	if got := strings.Count(author.Get("/rooms/1", 200).Body.String(), "Text without a file"); got != 1 {
		t.Fatalf("got %d copies of the message, want one", got)
	}
	fields.Set("message[body]", "<div><br></div>")
	post(422, empty)
	post(303, webtest.File{Field: empty.Field, Name: "moon.txt", Data: []byte("moon")})
	if !strings.Contains(author.Get("/searches?q=moon", 200).Body.String(), "moon.txt") {
		t.Fatal("blank editor caption hid the filename from search")
	}
}

func messageFileID(t *testing.T, db *sql.DB, message int64) string {
	t.Helper()
	var file string
	if err := db.QueryRowContext(t.Context(), "SELECT file_id FROM message_files WHERE message_id=?", message).Scan(&file); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestMessageFiles(t *testing.T) {
	t.Parallel()
	db, ada, pat := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author, reader := signedIn(t, app, ada), signedIn(t, app, pat)
	token := author.GetToken("/rooms/1")
	post := func(status int, files ...webtest.File) string {
		t.Helper()
		r := webtest.Multipart(t, "/rooms/1/messages", url.Values{"authenticity_token": {token}}, files...)
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		return author.Do(r, status).Body.String()
	}
	exec := func(q string) {
		t.Helper()
		if _, execErr := db.ExecContext(t.Context(), q); execErr != nil {
			t.Fatal(execErr)
		}
	}
	photo, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	part := webtest.File{Field: "message[attachment]", Name: "campfire.png", Data: photo}
	large := webtest.File{Field: part.Field, Name: "large", Data: make([]byte, (1<<20)+1)}
	if got := post(422, large); got != "Attachment is larger than 1 MB" {
		t.Fatal(got)
	}
	post(400, large, webtest.File{Field: "extra", Name: "another"})
	post(400, part, part)
	post(400, part, webtest.File{Field: "message[body]", Name: "extra"})
	exec("CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END")
	post(500, part)
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM message_files").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	exec("DROP TRIGGER fail")
	const path = "/rooms/1/messages/1/attachment"
	const preview = path + "?preview"
	live := post(200, part)
	checkFirstBroadcast(t, db, []byte(live))
	file := messageFileID(t, db, 1)
	download := path + "?file=" + file
	pinned := preview + "&file=" + file
	for _, target := range []string{download, download + "&quote", path + "?quote"} {
		if got := reader.Get(target, 200); !bytes.Equal(got.Body.Bytes(), photo) {
			t.Fatalf("expected original file at %s", target)
		}
	}
	reader.Get(pinned, 200)
	reader.Get(download+"x", 404)
	reader.Get(pinned+"x", 404)
	reader.Get(preview+"&file=", 404)
	reader.Get(path+"?file=", 404)
	reader.Get(path+"?file="+file+"&file=other", 404)
	for _, body := range []string{live, reader.Get("/rooms/1", 200).Body.String(), reader.Get("/rooms/1/messages/1", 200).Body.String()} {
		if !strings.Contains(body, `href="/rooms/1/@1"`) ||
			!strings.Contains(body, path+"?file="+file+"&amp;preview") || !strings.Contains(body, "campfire.png") ||
			!strings.Contains(body, `class="message__attachment" width="284" height="312"`) {
			t.Fatal(body)
		}
	}
	if _, err := png.DecodeConfig(reader.Get(preview, 200).Body); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
	req.Header.Set("Range", "bytes=0-5")
	if got := reader.Do(req, 206); !bytes.Equal(got.Body.Bytes(), photo[:6]) || !strings.Contains(got.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal(got.Header())
	}
	reader.Get("/rooms/2/messages/1/attachment", 404)
	part.Data = []byte("<script>alert(1)</script>")
	if got := post(200, part); strings.Contains(got, "?preview") || strings.Contains(got, "&amp;preview") || strings.Contains(got, "alert(1)") {
		t.Fatal(got)
	}
	const broken = "/rooms/1/messages/2/attachment"
	reader.Get(broken+"?preview", 404)
	if got := reader.Get(broken, 200); got.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(got.Body.Bytes(), part.Data) {
		t.Fatal(got.Header())
	}
	part.Name, part.Data = "moon.pdf", []byte("%PDF-1.7\n")
	if got := post(200, part); !strings.Contains(got, "Download moon.pdf") || strings.Contains(got, "&amp;preview") {
		t.Fatal(got)
	}
	reader.Get("/rooms/1/messages/3/attachment?preview", 404)
	var banner bytes.Buffer
	if err := png.Encode(&banner, image.NewRGBA64(image.Rect(0, 0, 16385, 1))); err != nil {
		t.Fatal(err)
	}
	post(200, webtest.File{Field: part.Field, Name: "banner.png", Data: banner.Bytes()})
	const wide = "/rooms/1/messages/4/attachment"
	reader.Get(wide+"?preview", 404)
	if !bytes.Equal(reader.Get(wide, 200).Body.Bytes(), banner.Bytes()) {
		t.Fatal("over-wide original changed")
	}
	readerToken := reader.GetToken("/rooms/1")
	exec("DELETE FROM memberships WHERE user_id=2 AND room_id=1")
	reader.Do(webtest.Multipart(t, "/rooms/1/messages", url.Values{"authenticity_token": {readerToken}}, part), 404)
	reader.Get(path, 404)
	reader.Get(preview, 404)
	reader.Get(download, 404)
	reader.Get(pinned, 404)
	author.Get(path, 200)
}

func TestAttachmentCaptionSearch(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, token)
	csrf := author.GetToken("/rooms/1")
	photo, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	const path = "/rooms/1/messages/1"
	fields := url.Values{"authenticity_token": {csrf}, "message[body]": {"<p>Fish &amp; <strong>chips</strong></p>"}}
	file := webtest.File{Field: "message[attachment]", Name: "moon.png", Data: photo}
	author.Do(webtest.Multipart(t, "/rooms/1/messages", fields, file), 303)
	body := author.Get(path, 200).Body.String()
	if !strings.Contains(body, "moon.png") || strings.Contains(body, "chips") {
		t.Fatal("expected the image in place of the caption")
	}
	preview := path + "/attachment?preview&file=" + messageFileID(t, db, 1)
	author.Get(preview, 200)
	check := func(term string, found bool) {
		t.Helper()
		hits := author.Get("/searches?q="+term, 200).Body.String()
		if strings.Contains(hits, "moon.png") != found {
			t.Fatalf("search for %q should find moon.png = %t", term, found)
		}
	}
	check("chips", true)
	check("moon", false)
	author.Post(path, url.Values{"authenticity_token": {csrf}, "_method": {"PATCH"}, "message[body]": {""}}, 302)
	author.Get(preview, 200)
	check("chips", false)
	check("moon", true)
	author.Post(path, url.Values{"authenticity_token": {csrf}, "_method": {"DELETE"}}, 303)
	author.Get(preview, 404)
	author.Get(path+"/attachment", 404)
	check("moon", false)
	var remaining int
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM message_files) +
 (SELECT count(*) FROM message_file_parts) + (SELECT count(*) FROM message_search_index)`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("rows left after deleting the message: %d, %v", remaining, err)
	}
}

func TestReplaceMessageFile(t *testing.T) {
	t.Parallel()
	db, ada, pat := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	author, reader := signedIn(t, app, ada), signedIn(t, app, pat)
	const path = "/rooms/1/messages/1"
	const file = path + "/attachment"
	token := author.GetToken("/rooms/1")
	author.Post("/rooms/1/messages", url.Values{"authenticity_token": {token}, "message[body]": {"Keep me"}}, 303)
	edit := func(actor *webtest.Session, name string, want int, caption ...string) {
		t.Helper()
		fields := url.Values{"authenticity_token": {actor.GetToken("/rooms/1")}}
		if caption != nil {
			fields["message[body]"] = caption
		}
		req := webtest.Multipart(t, path, fields, webtest.File{Field: "message[attachment]", Name: name, Data: []byte(name)})
		req.Method = "PATCH"
		actor.Do(req, want)
	}
	check := func(name, caption string) {
		t.Helper()
		stored, err := chat.Messages.Find(t.Context(), records, 1)
		if err != nil || stored.Body != caption {
			t.Fatalf("stored body %q, want %q: %v", stored.Body, caption, err)
		}
		body := reader.Get(path, 200).Body.String()
		if (caption != "" && strings.Contains(body, caption)) || !strings.Contains(body, name) || reader.Get(file, 200).Body.String() != name {
			t.Fatal(body)
		}
	}
	edit(reader, "forbidden.txt", 403)
	// A non-author should never reach attachment validation.
	edit(reader, "..", 403)
	edit(author, "..", 422)
	edit(reader, "file.txt", 403, "duplicate", "caption")
	edit(author, "file.txt", 400, "duplicate", "caption")
	reader.Get(file, 404)
	edit(author, "first.txt", 302)
	check("first.txt", "Keep me")
	first := file + "?file=" + messageFileID(t, db, 1)
	if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END"); err != nil {
		t.Fatal(err)
	}
	detach := func(status int, body ...string) {
		t.Helper()
		fields := url.Values{"_method": {"PATCH"}, "authenticity_token": {token}, "message[attachment]": {""}}
		if body != nil {
			fields["message[body]"] = body
		}
		author.Post(path, fields, status)
	}
	detach(500, "Rollback")
	check("first.txt", "Keep me")
	edit(author, "second.txt", 500, "Changed")
	check("first.txt", "Keep me")
	if got := reader.Get(first, 200).Body.String(); got != "first.txt" {
		t.Fatal("rollback changed the download", got)
	}
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	edit(author, "second.txt", 302, "Changed")
	check("second.txt", "Changed")
	reader.Get(first, 404)
	stale := httptest.NewRequestWithContext(t.Context(), "GET", first, nil)
	stale.Header.Set("Range", "bytes=0-2")
	reader.Do(stale, 404)
	edit(author, "third.txt", 302, "")
	check("third.txt", "")
	if strings.Contains(reader.Get(path, 200).Body.String(), "Changed") {
		t.Fatal("explicitly cleared caption survived")
	}
	if !strings.Contains(reader.Get("/searches?q=third", 200).Body.String(), "third.txt") {
		t.Fatal("cleared caption did not fall back to the new filename in search")
	}
	for _, caption := range []string{"New text", ""} {
		author.Post(path, url.Values{"_method": {"PATCH"}, "authenticity_token": {token}, "message[body]": {caption}}, 302)
		check("third.txt", caption)
	}
	edit(author, "", 302, "Multipart")
	for _, invalid := range [][]string{{"not-a-file"}, {"", ""}} {
		author.Post(path, url.Values{"_method": {"PATCH"}, "authenticity_token": {token}, "message[attachment]": invalid, "message[body]": {"Rejected"}}, 400)
	}
	check("third.txt", "Multipart")
	detach(302)
	reader.Get(file, 404)
	if !strings.Contains(reader.Get(path, 200).Body.String(), "Multipart") {
		t.Fatal("detaching the file lost the caption")
	}
	edit(author, "fourth.txt", 302, "Caption")
	edit(author, "fifth.txt", 302, " ")
	check("fifth.txt", "")
	edit(author, "sixth.txt", 302, "<div><br></div>")
	check("sixth.txt", "")
	edit(author, "seventh.txt", 302)
	check("seventh.txt", "")
	for _, term := range []string{"Caption", "fourth", "fifth", "sixth", "seventh"} {
		page := reader.Get("/searches?q="+term, 200).Body.String()
		if strings.Contains(page, "seventh.txt") != (term == "seventh") {
			t.Fatalf("wrong filename match for %q", term)
		}
	}
	detach(422)
	check("seventh.txt", "")
	detach(302, "Revealed")
	reader.Get(file, 404)
	for _, path := range []string{path, "/searches?q=revealed"} {
		if body := reader.Get(path, 200).Body.String(); !strings.Contains(body, "Revealed") || strings.Contains(body, "seventh.txt") {
			t.Fatal(body)
		}
	}
}

func TestVideoPlayback(t *testing.T) {
	t.Parallel()
	db, _, pat := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	// Model the worker's committed copy with a distinct second part.
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'','clip',1);
		INSERT INTO message_files(message_id,filename,media_type,playable_size) VALUES(1,'clip.mov','video/quicktime',1048580);
		INSERT INTO message_video_parts VALUES(1,0,zeroblob(1048576)),(1,1,x'7461696c')`); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		reader := signedIn(t, app, pat)
		file := messageFileID(t, db, 1)
		original := "/rooms/1/messages/1/attachment?file=" + file
		path := original + "&playable"
		for _, page := range []string{"/rooms/1", "/rooms/1/messages/1"} {
			markup := reader.Get(page, 200).Body.String()
			if !strings.Contains(markup, `src="`+original+`&amp;playable"`) || strings.Contains(markup, "poster=") {
				t.Fatal("expected playback without a poster on", page)
			}
		}
		reader.Get(original+"&preview", 404)
		get := func(span string, status int) *httptest.ResponseRecorder {
			t.Helper()
			req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
			req.Header.Set("Range", span)
			return reader.Do(req, status)
		}
		reader.Get(original+"x&playable", 404)
		first := get("bytes=0-1", 206)
		if first.Header().Get("Content-Type") != "video/mp4" || first.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(first.Body.Bytes(), []byte{0, 0}) {
			t.Fatal(first.Header(), first.Body.Len())
		}
		time.Sleep(2 * time.Hour)
		last := get("bytes=1048576-", 206)
		if last.Header().Get("Content-Range") != "bytes 1048576-1048579/1048580" || last.Body.String() != "tail" {
			t.Fatal(last.Header(), last.Body.Len())
		}
		if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=2 AND room_id=1"); err != nil {
			t.Fatal(err)
		}
		get("bytes=1048576-", 404)
	})
}

func TestLargeMessageFile(t *testing.T) {
	db, ada, pat := twoReaders(t)
	t.Setenv("MAX_ATTACHMENT_SIZE", "2.5 MB")
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	s := signedIn(t, app, ada)
	page := s.Get("/rooms/1", 200)
	if !strings.Contains(page.Body.String(), `data-limit="2621440" data-limit-label="2.5 MB"`) {
		t.Fatal("missing limit")
	}
	token := webtest.Token(t, page)
	post := func(data []byte, caption string, code int) string {
		t.Helper()
		fields := url.Values{"authenticity_token": {token}, "message[body]": {caption}}
		r := webtest.Multipart(t, "/rooms/1/messages", fields, webtest.File{Field: "message[attachment]", Name: "original", Data: data})
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		return s.Do(r, code).Body.String()
	}
	data := bytes.Repeat([]byte{1, 2, 3, 4, 5}, 1<<19)
	post(append(data, make([]byte, 128<<10)...), "", 413)
	post(data, strings.Repeat("x", 64<<10), 200)
	if got := post(append(data, 1), "", 422); got != "Attachment is larger than 2.5 MB" {
		t.Fatal(got)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1/messages/1/attachment", nil)
	req.Header.Set("Range", "bytes=1048572-1048581")
	got := s.Do(req, 206)
	if !bytes.Equal(got.Body.Bytes(), data[1048572:1048582]) || got.Header().Get("Content-Range") != "bytes 1048572-1048581/2621440" {
		t.Fatal(got.Header())
	}

	// The HTTP writer stalls after accepting the first bytes. Revocation
	// must get the only database connection before delivery resumes.
	db.SetMaxOpenConns(1)
	for _, change := range []struct{ name, sql string }{
		{"replacement", "UPDATE message_files SET file_id=lower(hex(randomblob(16))) WHERE message_id=1"},
		{"rejoin", "DELETE FROM memberships WHERE room_id=1 AND user_id=2; INSERT INTO memberships(room_id,user_id) VALUES(1,2)"},
		{"revocation", "DELETE FROM memberships WHERE room_id=1 AND user_id=2"},
		{"purge", "DELETE FROM messages WHERE id=1"},
	} {
		t.Run(change.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1/messages/1/attachment", nil)
			viewer := pat
			if change.name == "purge" {
				viewer = ada
			}
			req.AddCookie(requestCookie("session_token", viewer))
			dst := &firstWrite{ResponseRecorder: httptest.NewRecorder(), run: func() {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				if _, err := db.ExecContext(ctx, change.sql); err != nil {
					t.Fatal(err)
				}
			}}
			defer func() {
				v := recover()
				if cause, ok := v.(error); !ok || !errtree.Exact(cause, http.ErrAbortHandler) || dst.Code != 200 || !bytes.Equal(dst.Body.Bytes(), data[:1<<20]) {
					t.Fatalf("interrupted download: panic %v, status %d, bytes %d", v, dst.Code, dst.Body.Len())
				}
			}()
			app.ServeHTTP(dst, req)
		})
	}
}

// Force the same schedule on every run. A download stops accepting bytes,
// another file starts uploading, and a text post commits while both wait.
func TestStalledTransfers(t *testing.T) {
	db, ada, pat := twoReaders(t)
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	t.Setenv("MAX_ATTACHMENT_SIZE", "25 MB")
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, ada)
	token := author.GetToken("/rooms/1")
	fields := url.Values{"authenticity_token": {token}}
	data := make([]byte, 25<<20)
	for i := range data {
		data[i] = byte(i*31 + (i >> 20))
	}
	upload := func() *http.Request {
		r := webtest.Multipart(t, "/rooms/1/messages", fields, webtest.File{Field: "message[attachment]", Name: "archive.bin", Data: data})
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		return r
	}
	first := upload()
	start := time.Now()
	author.Do(first, 200)
	t.Log("upload", time.Since(start))

	postWhileStalled := duringRead(func() {
		if held := db.Stats().InUse; held != 0 {
			t.Fatalf("stalled transfers hold %d connections", held)
		}
		postStart := time.Now()
		author.Post("/rooms/1/messages", url.Values{"authenticity_token": {token}, "message[body]": {"while stalled"}}, 303)
		t.Log("post", time.Since(postStart))
		var busy, log, copied int
		if err := db.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &copied); err != nil || busy != 0 || log != 0 {
			t.Fatalf("checkpoint: busy=%d log=%d copied=%d err=%v", busy, log, copied, err)
		}
	})
	reader := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1/messages/1/attachment", nil)
	reader.AddCookie(requestCookie("session_token", pat))
	dst := &firstWrite{ResponseRecorder: httptest.NewRecorder()}
	dst.run = func() {
		if dst.Body.Len() >= len(data) {
			t.Fatal("buffered entire download")
		}
		second := upload()
		body := second.Body
		second.Body = io.NopCloser(io.MultiReader(io.LimitReader(body, 2<<20), postWhileStalled, body))
		author.Do(second, 200)
	}
	start = time.Now()
	app.ServeHTTP(dst, reader)
	t.Log("download including stalled work", time.Since(start))
	if dst.run != nil || dst.Code != 200 || !bytes.Equal(dst.Body.Bytes(), data) {
		t.Fatalf("download status %d, length %d", dst.Code, dst.Body.Len())
	}
	room := author.Get("/rooms/1", 200).Body.String()
	if !strings.Contains(room, "while stalled") || !strings.Contains(room, "/rooms/1/messages/3/attachment") {
		t.Fatal("lost concurrent post or second attachment")
	}
}

type duringRead func()

func (f duringRead) Read([]byte) (int, error) {
	f()
	return 0, io.EOF
}

type firstWrite struct {
	*httptest.ResponseRecorder
	run func()
}

func (w *firstWrite) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if w.run != nil {
		w.run()
		w.run = nil
	}
	return n, err
}

// Once's UploadedScriptGuard guards reads after storage selects a type.
// Campfire serves originals as attachments regardless of the type sent.
func TestUploadTypes(t *testing.T) {
	t.Parallel()
	db, ada, pat := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author, reader := signedIn(t, app, ada), signedIn(t, app, pat)
	fields := url.Values{"authenticity_token": {author.GetToken("/rooms/1")}}
	id := 0
	check := func(name, media, data string) {
		t.Helper()
		id++
		part := webtest.File{Field: "message[attachment]", Name: name, ContentType: media, Data: []byte(data)}
		post := webtest.Multipart(t, "/rooms/1/messages", fields, part)
		post.Header.Set("Accept", "text/vnd.turbo-stream.html")
		author.Do(post, 200)
		path := fmt.Sprintf("/rooms/1/messages/%d/attachment", id)
		for _, method := range []string{"GET", "HEAD"} {
			res := reader.Do(httptest.NewRequestWithContext(t.Context(), method, path, nil), 200)
			h := res.Header()
			if h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") {
				t.Fatalf("%s %s served as %v", method, media, h)
			}
		}
	}
	for _, media := range []string{
		"application/ecmascript", "application/javascript", "application/x-ecmascript", "application/x-javascript",
		"text/ecmascript", "text/javascript", "text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
		"text/javascript1.3", "text/javascript1.4", "text/javascript1.5", "text/jscript", "text/livescript",
		"text/x-ecmascript", "text/x-javascript", "Text/JavaScript; charset=utf-8",
	} {
		check("probe.js", media, "void 0")
	}
	// Once preserves these media types. Grail serves all originals as downloads.
	check("picture.png", "image/png", "\x89PNG\r\n\x1a\n")
	check("clip.mp4", "video/mp4", "\x00\x00\x00\x14ftypisom\x00\x00\x00\x00mp42")
	check("note.mp3", "audio/mpeg", "ID3recording")
	check("document.pdf", "application/pdf", "%PDF-1.7")
	check("notes.txt", "text/plain", "Meeting notes")
	if h := reader.Get("/assets/composer.js", 200).Header(); !strings.Contains(h.Get("Content-Type"), "javascript") {
		t.Fatalf("application script served as %v", h)
	}
}

func TestAttachmentAccess(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	guest := webtest.New(t, app, "http://campfire.example")
	author := signedIn(t, app, token)
	const path = "/rooms/1/messages/1/attachment"
	upload := func(client *webtest.Session, form string, status int) {
		t.Helper()
		fields := url.Values{"authenticity_token": {client.GetToken(form)}}
		file := webtest.File{Field: "message[attachment]", Name: "clip.txt", Data: []byte("0123456789")}
		client.Do(webtest.Multipart(t, "/rooms/1/messages", fields, file), status)
	}
	upload(guest, "/session/new", 303)
	author.Get(path, 404)
	upload(author, "/rooms/1", 303)
	guest.Get(path, 302)
	for _, method := range []string{"GET", "HEAD"} {
		req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		req.Header.Set("Range", "bytes=2-5")
		res := author.Do(req, 206)
		want := "2345"
		if method == "HEAD" {
			want = ""
		}
		if res.Body.String() != want || res.Header().Get("Content-Range") != "bytes 2-5/10" || res.Header().Get("Content-Length") != "4" {
			t.Fatal(method, res.Header(), res.Body)
		}
	}
	get := func(span string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		req.Header.Set("Range", span)
		return author.Do(req, status)
	}
	for _, tc := range []struct{ span, body, contentRange string }{
		{"bytes=-3", "789", "bytes 7-9/10"},
		{"bytes=6-", "6789", "bytes 6-9/10"},
	} {
		res := get(tc.span, 206)
		h := res.Header()
		if res.Body.String() != tc.body || h.Get("Content-Range") != tc.contentRange || h.Get("Accept-Ranges") != "bytes" ||
			h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(h.Get("Content-Disposition"), "attachment;") || h.Get("Cache-Control") != "no-store" {
			t.Fatal(tc.span, h, res.Body)
		}
	}
	for _, span := range []string{"bytes=", "bytes=-0", "bytes=-000", "bytes=999999-", "bytes=0-1,4-5"} {
		get(span, 416)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE room_id=1 AND user_id=1"); err != nil {
		t.Fatal(err)
	}
	get("bytes=2-5", 404)
}

func TestRailsAttachmentOrientation(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	fixtures, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, fixtures)
	raw, err := fixtures.ReadFile("activestorage/test/fixtures/files/racecar_rotated.jpg")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MAX_ATTACHMENT_SIZE", "2 MB")
	db, ada, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, ada)
	const messages = "/rooms/1/messages"
	const download = messages + "/1/attachment"
	photo := webtest.File{Field: "message[attachment]", Name: "phone.jpg", Data: raw}
	for _, method := range []string{"POST", "PATCH"} {
		fields := url.Values{"authenticity_token": {author.GetToken("/rooms/1")}}
		if method == "POST" {
			author.Do(webtest.Multipart(t, messages, fields, photo), 303)
		} else {
			if _, err := db.ExecContext(t.Context(), "UPDATE message_files SET preview=x'00', preview_width=1200, preview_height=800 WHERE message_id=1"); err != nil {
				t.Fatal(err)
			}
			req := webtest.Multipart(t, messages+"/1", fields, photo)
			req.Method = method
			author.Do(req, 302)
		}
		cfg, err := png.DecodeConfig(author.Get(download+"?preview", 200).Body)
		if err != nil || cfg.Width != 533 || cfg.Height != 800 {
			t.Fatal(method, cfg, err)
		}
		for _, path := range []string{"/rooms/1", messages + "/1"} {
			body := author.Get(path, 200).Body.String()
			if !strings.Contains(body, `class="message__attachment" width="533" height="800"`) ||
				!strings.Contains(body, `--preview-width: 533px`) {
				t.Errorf("%s: %s did not reserve portrait space for the preview", method, path)
			}
		}
		if !bytes.Equal(author.Get(download, 200).Body.Bytes(), raw) {
			t.Fatal(method, "original changed")
		}
	}
}

func TestMessageParameterShapes(t *testing.T) {
	t.Parallel()
	db, ada, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, ada)
	const path = "/rooms/1/messages"
	token := author.GetToken("/rooms/1")
	fields := url.Values{"authenticity_token": {token}, "message[body]": {"original"}}
	file := webtest.File{Field: "message[attachment]", Name: "note.txt", Data: []byte("old")}
	author.Do(webtest.Multipart(t, path, fields, file), 303)

	snapshot := func() [5]int {
		t.Helper()
		var s [5]int
		err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM messages),
 (SELECT count(*) FROM messages m JOIN message_files f ON f.message_id=m.id
  WHERE m.body='original' AND f.filename='note.txt'),
 (SELECT count(*) FROM message_file_parts WHERE data=cast('old' AS blob)),
 (SELECT count(*) FROM grail_jobs_pending), (SELECT count(*) FROM grail_cable_messages)`).
			Scan(&s[0], &s[1], &s[2], &s[3], &s[4])
		if err != nil || s[1] != 1 || s[2] != 1 {
			t.Fatal(s, err)
		}
		return s
	}
	rejected := func(res *httptest.ResponseRecorder) {
		t.Helper()
		if res.Header().Get("Location") != "" || strings.Contains(res.Body.String(), "changed") {
			t.Fatal("ambiguous input redirected or reflected", res.Header(), res.Body)
		}
	}
	before := snapshot()
	for _, target := range []string{path, path + "/1"} {
		edit := url.Values{"authenticity_token": {token}, "message[body]": {"changed"}}
		if target != path {
			edit.Set("_method", "PATCH")
		}
		for _, text := range []string{"", "text"} {
			edit.Set(file.Field, text)
			rejected(author.Do(webtest.Multipart(t, target, edit, file), 400))
		}
		edit.Del(file.Field)
		edit.Set("message[body]", strings.Repeat("x", chat.MaxMessageBody+1))
		rejected(author.Do(webtest.Multipart(t, target, edit, file), 400))
		edit.Set("message[body]", strings.Repeat("<div>", 110)+"deep")
		author.Do(webtest.Multipart(t, target, edit, file), 422)
		for _, key := range []string{"message[body]", "message[client_message_id]"} {
			values := url.Values{"authenticity_token": {token}, "message[body]": {"changed"}, "message[client_message_id]": {"new"}}
			if target != path {
				values.Set("_method", "PATCH")
			}
			collision := webtest.File{Field: key, Name: "extra.txt", Data: []byte("extra")}
			rejected(author.Do(webtest.Multipart(t, target, values, collision), 400))
			values.Add(key, "again")
			rejected(author.Post(target, values, 400))
			rejected(author.Do(webtest.Multipart(t, target, values, file), 400))
			values.Del(key)
			rejected(author.Do(webtest.Multipart(t, target, values, collision), 400))
		}
	}
	if after := snapshot(); after != before {
		t.Fatalf("ambiguous submissions changed state from %v to %v", before, after)
	}
}
