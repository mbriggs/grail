package web_test

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/testdata"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

const importsPath = "/account/imports"

// A running import checks again by itself, in case the worker has stopped.
const refresh = `<meta http-equiv="refresh" content="60">`

func TestImportAdministration(t *testing.T) {
	t.Parallel()
	db, admin, member := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	client := webtest.New(t, app, "http://once.test")
	client.Get(importsPath+"/new", 302)
	const invalid = importsPath + "/bad"
	client.Get(invalid, 302)
	client.SetSession(controllers.SessionCookie, admin)
	csrf := client.GetToken(importsPath + "/new")
	fields := url.Values{"authenticity_token": {csrf}}
	bad := webtest.File{Field: "import[export]", Name: "bad.json", Data: []byte("bad")}
	client.Post(importsPath, fields, 400)
	client.Do(webtest.Multipart(t, importsPath, fields, bad, bad), 400)
	client.Get(importsPath+"/999", 404)
	client.Get(invalid, 404)
	client.Post(invalid+"/retry", fields, 404)
	const show = importsPath + "/1"
	for range 2 {
		if loc := client.Do(webtest.Multipart(t, importsPath, fields, bad), 302).Header().Get("Location"); loc != show {
			t.Fatal(loc)
		}
	}
	if loc := client.Get(importsPath+"/new", 302).Header().Get("Location"); loc != show {
		t.Fatal(loc)
	}
	// A running import takes precedence over looking up the retry target.
	if loc := client.Post(invalid+"/retry", fields, 302).Header().Get("Location"); loc != show {
		t.Fatal(loc)
	}
	client.Get(invalid+"?id=1", 404)
	if p := client.Get(show, 200); !strings.Contains(p.Body.String(), "Reading the export") || !strings.Contains(p.Body.String(), refresh) {
		t.Fatal(p.Body.String())
	}
	poll, registerErr := chat.ImportJobs(records, 1024)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if worked, pollErr := poll(ctx); !worked || pollErr != nil {
		t.Fatal(worked, pollErr)
	}
	p := client.Get(show, 200)
	if !strings.Contains(html.UnescapeString(p.Body.String()), "This isn't a Slack or Discord export") || strings.Contains(p.Body.String(), refresh) {
		t.Fatal(p.Body.String())
	}
	for range 2 {
		if loc := client.Post(show+"/retry", fields, 302).Header().Get("Location"); loc != show {
			t.Fatal(loc)
		}
	}
	run, err := chat.ImportRuns.Find(ctx, records, 1)
	if err != nil || run.CreatorID != 1 || run.Status != "pending" || run.Failure != "" || run.Attempt != 1 {
		t.Fatal("retry did not requeue the original import", run, err)
	}
	var n int
	if scanErr := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_jobs_pending WHERE queue='campfire.import'").Scan(&n); scanErr != nil || n != 1 {
		t.Fatal(n, scanErr)
	}
	if _, execErr := db.ExecContext(t.Context(), "UPDATE import_runs SET updated_at=0"); execErr != nil {
		t.Fatal(execErr)
	}
	if !strings.Contains(client.Get(show, 200).Body.String(), "stopped making progress") {
		t.Fatal("missing stalled retry")
	}
	if worked, pollErr := poll(ctx); !worked || pollErr != nil {
		t.Fatal(worked, pollErr)
	}
	run, err = chat.ImportRuns.Find(ctx, records, run.ID)
	if err != nil || run.Status != "failed" || run.Failure != "unreadable" || run.Attempt != 2 {
		t.Fatal("retry did not process the same archive", run, err)
	}
	client.SetSession(controllers.SessionCookie, member)
	fields.Set("authenticity_token", client.GetToken("/users/me/profile"))
	client.Get(show, 403)
	client.Get(invalid, 403)
	client.Post(invalid+"/retry", fields, 403)
	client.Get(importsPath+"/new", 403)
	client.Post(show+"/retry", fields, 403)
	client.Do(webtest.Multipart(t, importsPath, fields, bad), 403)
}

func TestImportProgress(t *testing.T) {
	t.Parallel()
	db, admin, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, admin)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO import_runs(id,creator_id,byte_size,status,updated_at) VALUES(1,1,42,'processing',?)", time.Now().UnixMicro()); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		text        string
		done, total int
	}{
		{done: 0, total: 0, text: "Reading the export…"},
		{done: 0, total: 1, text: "0 of 1 room done"},
		{done: 1, total: 2, text: "1 of 2 rooms done"},
	} {
		if _, err := db.ExecContext(t.Context(), "UPDATE import_runs SET rooms_imported=?,rooms_total=? WHERE id=1", step.done, step.total); err != nil {
			t.Fatal(err)
		}
		page := client.Get(importsPath+"/1", 200)
		if !strings.Contains(page.Body.String(), step.text) || !strings.Contains(page.Body.String(), refresh) {
			t.Fatalf("expected %q with automatic refresh", step.text)
		}
	}
}

func TestImportUpload(t *testing.T) {
	db, admin, member := twoReaders(t)
	records := sqlite.Wrap(db)
	t.Setenv("MAX_ATTACHMENT_SIZE", "1MB")
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "http://once.test")
	archive := `{"channel":{"id":"100","name":"Ship"},"messages":[]}` + strings.Repeat(" ", 2<<20)
	submit := func(path, csrf string, code int, read bool) {
		t.Helper()
		b := strings.NewReader(archive)
		r := httptest.NewRequestWithContext(t.Context(), "POST", path, b)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-CSRF-Token", csrf)
		client.Do(r, code)
		if (b.Len() == 0) != read || (!read && b.Len() != len(archive)) {
			t.Fatal("remaining bytes", b.Len())
		}
	}
	client.SetSession(controllers.SessionCookie, member)
	submit(importsPath, client.GetToken("/users/me/profile"), 403, false)
	client.SetSession(controllers.SessionCookie, admin)
	csrf := client.GetToken(importsPath + "/new")
	submit(importsPath, "", 403, false)
	submit("/rooms/1/messages", csrf, 413, false)
	fields := url.Values{"authenticity_token": {csrf}}
	file := webtest.File{Field: "import[export]", Name: "export.json", Data: []byte(archive)}
	client.Do(webtest.Multipart(t, importsPath, fields, file), 413)
	client.Post(importsPath, url.Values{"authenticity_token": {csrf}, "export": {archive}}, 413)
	submit(importsPath, csrf, 302, true)
	submit(importsPath, csrf, 302, false)
	poll, registerErr := chat.ImportJobs(records, 1024)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if worked, err := poll(t.Context()); !worked || err != nil {
		t.Fatal(worked, err)
	}
	client.SetCookie(requestCookie("last_room", "2"))
	destination := func(want string) {
		t.Helper()
		if loc := client.Get(importsPath+"/1", 302).Header().Get("Location"); loc != want {
			t.Fatalf("completed import redirected to %s, want %s", loc, want)
		}
	}
	destination("/rooms/1")
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	destination("/rooms/2")
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	destination("/")
}

// Pause after the first byte, once filters have run and the upload owns a slot.
type duringUpload func()

func (f duringUpload) Read([]byte) (int, error) {
	f()
	return 0, io.EOF
}

func TestOverlappingImports(t *testing.T) {
	t.Parallel()
	db, admin, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	if err := accounts.CreateBot(t.Context(), records, 1, accounts.BotEdit{Name: new("Bender")}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Find(t.Context(), records, 3)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "http://once.test")
	client.SetSession(controllers.SessionCookie, admin)
	csrf := client.GetToken(importsPath + "/new")
	submit := func(body io.Reader, code int) http.Header {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", importsPath, body)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-CSRF-Token", csrf)
		return client.Do(r, code).Header()
	}
	body := func(name string, next duringUpload) io.Reader {
		return io.MultiReader(strings.NewReader("a"), next, strings.NewReader(name))
	}
	role := func(actor, user int64, role string) {
		t.Helper()
		if changeRoleErr := accounts.ChangeRole(t.Context(), records, actor, user, role); changeRoleErr != nil {
			t.Fatal(changeRoleErr)
		}
	}
	role(1, 2, "administrator")
	submit(body(" revoked upload", func() { role(2, 1, "member") }), 403)
	role(2, 1, "administrator")
	second := body(" faster upload", func() {
		unread := strings.NewReader("busy")
		if h := submit(unread, 503); h.Get("Retry-After") != "1" || unread.Len() != 4 {
			t.Fatal(h, unread.Len())
		}
		// Imports, browser forms and bot messages share both slots.
		file := webtest.File{Field: "attachment", Name: "note.txt", Data: []byte("hi")}
		api := webtest.Multipart(t, "/rooms/1/bot/messages", nil, file)
		api.Body = io.NopCloser(&onRead{api.Body, func() { t.Error("parsed bot upload while both slots were busy") }})
		api.Header.Set("Authorization", "Bearer "+bot.Key())
		form := webtest.Multipart(t, importsPath, url.Values{"authenticity_token": {csrf}}, file)
		for _, r := range []*http.Request{api, form} {
			w := client.Do(r, 503)
			if w.Header().Get("Retry-After") != "1" || w.Body.String() != "Uploads busy. Try again.\n" {
				t.Fatal(w.Header(), w.Body.String())
			}
		}
	})
	first := body(" slower upload", func() {
		if h := submit(second, 302); h.Get("Location") != importsPath+"/1" {
			t.Fatal(h)
		}
	})
	if h := submit(first, 302); h.Get("Location") != importsPath+"/1" {
		t.Fatal(h)
	}
	var runs, jobs int
	var archive string
	err = db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM import_runs), group_concat(data, ''),
 (SELECT count(*) FROM grail_jobs_pending WHERE queue='campfire.import') FROM import_parts`).Scan(&runs, &archive, &jobs)
	if err != nil || runs != 1 || archive != "a faster upload" || jobs != 1 {
		t.Fatal(runs, archive, jobs, err)
	}
}

func TestBrowserImports(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	poll, registerErr := chat.ImportJobs(records, 1024)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, err := poll(r.Context()); !ok || err != nil {
			t.Errorf("import poll %v %v", ok, err)
			w.WriteHeader(500)
		}
	}))
	defer worker.Close()
	archive := filepath.Join(t.TempDir(), "discord.zip")
	if err := os.WriteFile(archive, testdata.BundledDiscord(t), 0600); err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "imports", admin, worker.URL, archive)
	run, err := chat.ImportProgress(t.Context(), records, 3)
	if err != nil || run.Status != "completed" || run.Source != "discord" || run.RoomsImported != 2 || run.RoomsTotal != 2 {
		t.Fatal(run, err)
	}
	var retained string
	if err := db.QueryRowContext(t.Context(), "SELECT group_concat(import_run_id) FROM import_parts").Scan(&retained); err != nil || retained != "1" {
		t.Fatalf("expected only failed archive 1 to remain, got %q (%v)", retained, err)
	}
}

func TestImportSubscription(t *testing.T) {
	db, admin, member := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	subscribe := func(token string) (actioncable.Channel, error) {
		req := httptest.NewRequestWithContext(ctx, "GET", "/cable", nil)
		req.AddCookie(requestCookie(string(controllers.SessionCookie), token))
		conn, connectErr := app.Sockets.Connect(req)
		if connectErr != nil {
			t.Fatal(connectErr)
		}

		return conn.Channels["ImportsChannel"](ctx, nil)
	}
	if _, subscribeErr := subscribe(member); !errors.Is(subscribeErr, actioncable.ErrReject) {
		t.Fatal(subscribeErr)
	}
	ch, err := subscribe(admin)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	log := cable.Log{DB: records}
	if _, broadcastErr := log.Broadcast(ctx, chat.ImportTopic, []byte("refresh")); broadcastErr != nil {
		t.Fatal(broadcastErr)
	}
	// Revoke after a committed notification but before it reaches the socket.
	if _, execErr := db.ExecContext(t.Context(), "UPDATE users SET role='member' WHERE id=1"); execErr != nil {
		t.Fatal(execErr)
	}
	err = ch.Stream(ctx, func(context.Context, any) error {
		t.Fatal("demoted administrator received a refresh")
		return nil
	})
	if !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
}
