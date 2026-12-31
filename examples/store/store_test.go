package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/internal/querydescribe"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/schema"
	schemapg "github.com/mbriggs/grail/schema/pg"
	grailweb "github.com/mbriggs/grail/web"
	"golang.org/x/net/html"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

var (
	storeRecordsCheckOnce sync.Once
	storeRecordsCheckErr  error
)

func storeSource(ctx context.Context, db *pgx.Conn, tables []schema.Table) ([]byte, error) {
	text, err := os.ReadFile("inventory/queries.sql")
	if err != nil {
		return nil, err
	}
	return recordgen.PostgreSQL.Generate("inventory", tables, recordgen.Options{Associations: true, Queries: recordgen.QueryFile{
		Dir: "inventory", Text: string(text),
		Describe: func(sql string) (recordgen.Description, error) { return querydescribe.Postgres(ctx, db, sql) },
	}})
}

func storeDB(t *testing.T) record.DB {
	t.Helper()
	return pg.Wrap(storeConn(t))
}

func storeConn(t *testing.T) *pgx.Conn {
	t.Helper()
	ctx := t.Context()
	pool := testdb.Postgres(t, os.DirFS("db/migrate"))
	conn, err := pool.Acquire(ctx)
	check(t, err)
	t.Cleanup(conn.Release)
	db := conn.Conn()
	storeRecordsCheckOnce.Do(func() {
		tables, err := schemapg.Inspect(ctx, db, "public")
		if err != nil {
			storeRecordsCheckErr = err
			return
		}
		want, err := storeSource(ctx, db, tables)
		if err != nil {
			storeRecordsCheckErr = err
			return
		}
		got, err := os.ReadFile("inventory/records.gen.go")
		if err != nil {
			storeRecordsCheckErr = err
			return
		}
		if !bytes.Equal(got, want) {
			storeRecordsCheckErr = errors.New("store models are stale, run grail db:generate against the migrated store")
		}
	})
	check(t, storeRecordsCheckErr)
	return db
}

type browser struct {
	handler http.Handler
	cookies map[string]*http.Cookie
	token   string
}

func (b *browser) request(t *testing.T, method, path string, form url.Values, status int) *httptest.ResponseRecorder {
	t.Helper()
	if form != nil {
		form.Set("authenticity_token", b.token)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, cookie := range b.cookies {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	for _, cookie := range w.Result().Cookies() {
		if b.cookies == nil {
			b.cookies = make(map[string]*http.Cookie)
		}
		if cookie.MaxAge < 0 {
			delete(b.cookies, cookie.Name)
		} else {
			b.cookies[cookie.Name] = cookie
		}
	}
	if match := regexp.MustCompile(`name="authenticity_token" value="([^"]+)"`).FindStringSubmatch(w.Body.String()); match != nil {
		b.token = match[1]
	}
	return w
}

func TestInvalidProduct(t *testing.T) {
	t.Parallel()
	b := browser{handler: web.Routes(nil)}
	b.request(t, "POST", "/products", url.Values{}, 403)
	b.request(t, "GET", "/products/new", nil, 200)
	if b.token == "" || len(b.cookies) == 0 {
		t.Fatal("missing CSRF protection")
	}
	realToken := b.token
	b.token = "invalid"
	b.request(t, "POST", "/products", url.Values{}, 403)
	b.token = realToken
	w := b.request(t, "POST", "/products", url.Values{"product[name]": {"  "}, "product[inventory_count]": {"twelve"}}, 422)
	for _, want := range []string{`value="twelve"`, "Enter a product name", "Enter a whole number"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Error(want)
		}
	}
	b.request(t, "GET", "/products/oops", nil, 404)
}

func editFields(t *testing.T, body, path string) url.Values {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	check(t, err)
	attr := func(n *html.Node, key string) string {
		for _, a := range n.Attr {
			if a.Key == key {
				return a.Val
			}
		}
		return ""
	}
	fields := url.Values{}
	for form := range doc.Descendants() {
		if form.Type != html.ElementNode || form.Data != "form" || attr(form, "action") != path || attr(form, "method") != "post" {
			continue
		}
		for input := range form.Descendants() {
			if input.Type == html.ElementNode && input.Data == "input" && attr(input, "type") == "hidden" {
				fields.Add(attr(input, "name"), attr(input, "value"))
			}
		}
	}
	for _, name := range []string{"authenticity_token", "_method", "version"} {
		if len(fields[name]) != 1 || fields.Get(name) == "" {
			t.Fatalf("expected one nonempty %s", name)
		}
	}
	if fields.Get("_method") != "PATCH" {
		t.Fatal("missing edit method")
	}
	return fields
}

func TestProductRequests(t *testing.T) {
	t.Parallel()
	db := storeConn(t)
	records := pg.Wrap(db)
	b := browser{handler: web.Routes(records)}
	ctx := t.Context()
	b.request(t, "GET", "/products?locale=fr&q=%ZZ", nil, 400)
	b.request(t, "GET", "/products/new", nil, 200)
	data := url.Values{"product[name]": {" <b>Black tea</b> "}, "product[inventory_count]": {"-1"}, "product[id]": {"99"}}
	b.request(t, "POST", "/products", data, 422)
	if n, err := inventory.Products.Count(ctx, records); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	data.Set("product[inventory_count]", "5")
	w := b.request(t, "POST", "/products", data, 303)
	path := w.Header().Get("Location")
	if path != "/products/1" {
		t.Fatal(path)
	}
	row, err := inventory.Products.Find(ctx, records, 1)
	check(t, err)
	if row.Name != "<b>Black tea</b>" || row.InventoryCount != 5 {
		t.Fatal(row)
	}
	const escaped = "&lt;b&gt;Black tea&lt;/b&gt;."
	for _, p := range []string{"/products", path + "/edit"} {
		if strings.Contains(b.request(t, "GET", p, nil, 200).Body.String(), "Created "+escaped) {
			t.Fatal("notice on wrong page")
		}
	}
	if _, ok := b.cookies["store_flash"]; !ok {
		t.Fatal("unrelated page consumed notice")
	}
	b.request(t, "HEAD", path, nil, 200)
	for i, p := range []string{path, path, "/products", "/products?q=Black"} {
		w = b.request(t, "GET", p, nil, 200)
		title := "Inventory"
		if p == path {
			title = "&lt;b&gt;Black tea&lt;/b&gt;"
		}
		if !strings.Contains(w.Body.String(), "<title>"+title+" · Stockroom</title>") {
			t.Fatal("wrong title", p, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "Created "+escaped) != (i == 0) || strings.Contains(w.Body.String(), "<b>Black tea</b>") {
			t.Fatal("incorrect create notice", i, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "&lt;b&gt;Black tea&lt;/b&gt;") {
			t.Fatal("missing escaped name", p)
		}
	}
	w = b.request(t, "GET", path+"/edit", nil, 200)
	fields := editFields(t, w.Body.String(), path)
	data["_method"] = fields["_method"]
	b.request(t, "POST", path, data, 400)
	initialVersion := fields.Get("version")
	for _, version := range [][]string{{initialVersion, "999"}, {"999", initialVersion}, {initialVersion, initialVersion}, {"-1"}, {"9223372036854775808"}} {
		data["version"] = version
		b.request(t, "POST", path, data, 400)
	}
	data.Set("version", initialVersion)
	data.Set("product[inventory_count]", "3x")
	w = b.request(t, "POST", path, data, 422)
	if !strings.Contains(w.Body.String(), `value="3x"`) {
		t.Fatal("lost input")
	}
	row, err = inventory.Products.Find(ctx, records, 1)
	check(t, err)
	if row.InventoryCount != 5 {
		t.Fatal("invalid save changed stock")
	}
	data.Set("product[inventory_count]", "0")
	b.request(t, "POST", path, data, 303)
	row, err = inventory.Products.Find(ctx, records, 1)
	check(t, err)
	if row.InventoryCount != 0 {
		t.Fatal(row)
	}
	if !strings.Contains(b.request(t, "GET", path, nil, 200).Body.String(), "Updated "+escaped) {
		t.Fatal("missing update notice")
	}
	data.Set("product[inventory_count]", "10")
	w = b.request(t, "POST", path, data, 409)
	if !strings.Contains(w.Body.String(), "Reload latest version") {
		t.Fatal("stale form has no recovery link")
	}
	row, err = inventory.Products.Find(ctx, records, 1)
	check(t, err)
	if row.InventoryCount != 0 {
		t.Fatal("stale update overwrote stock")
	}
	b.request(t, "POST", path, url.Values{"_method": {"DELETE"}}, 400)
	b.request(t, "POST", path, url.Values{"_method": {"DELETE"}, "version": {fmt.Sprint(row.LockVersion), initialVersion}}, 400)
	b.request(t, "POST", path, url.Values{"_method": {"DELETE"}, "version": {initialVersion}}, 409)
	b.request(t, "POST", path, url.Values{"_method": {"DELETE"}, "version": {fmt.Sprint(row.LockVersion)}}, 303)
	for _, want := range []bool{true, false} {
		if strings.Contains(b.request(t, "GET", "/products", nil, 200).Body.String(), "Deleted "+escaped) != want {
			t.Fatal("incorrect delete notice")
		}
	}
	b.request(t, "GET", path, nil, 404)
	b.request(t, "POST", path, url.Values{"_method": {"PUT"}, "version": {"0"}, "product[name]": {""}}, 404)
	check(t, db.Close(ctx))
	b.request(t, "GET", "/products", nil, 500)
}

func TestRestock(t *testing.T) {
	db := storeConn(t)
	records := pg.Wrap(db)
	ctx := t.Context()
	input := inventory.ProductInput{Name: "Tea"}
	p, err := input.Save(ctx, records, 0)
	check(t, err)
	b := browser{handler: web.Routes(records)}
	b.request(t, "GET", "/products/1", nil, 200)
	subscribe := func(email string, status int) {
		b.request(t, "POST", "/products/1/subscribers", url.Values{"subscriber[email]": {email}}, status)
	}
	subscribe("bad", 422)
	subscribe(strings.Repeat("a", 981-len("@example.org"))+"@example.org", 422)
	for _, emails := range [][]string{{"first@example.org", "second@example.org"}, {"second@example.org", "first@example.org"}} {
		w := b.request(t, "POST", "/products/1/subscribers", url.Values{"subscriber[email]": emails}, 422)
		if !strings.Contains(w.Body.String(), "Submit only one value.") || !strings.Contains(w.Body.String(), `value="`+emails[0]+`"`) {
			t.Fatal(w.Body)
		}
	}
	count, err := inventory.Subscribers.Count(ctx, records)
	check(t, err)
	if count != 0 {
		t.Fatalf("rejected submissions created %d subscribers", count)
	}
	const notice = "You’ll get an email"
	if strings.Contains(b.request(t, "GET", "/products/1?subscribed=1", nil, 200).Body.String(), notice) {
		t.Fatal("query parameter forged confirmation")
	}
	subscribe("Tea@Example.org", 303)
	for _, want := range []bool{true, false} {
		page := b.request(t, "GET", "/products/1", nil, 200)
		if strings.Contains(page.Body.String(), notice) != want {
			t.Fatalf("subscription confirmation, want %v", want)
		}
	}
	subscribe("tea@example.org", 303)
	subscribe("sam@example.org", 303)
	product, err := inventory.Products.Preload(inventory.Products.Subscribers).First(ctx, records)
	check(t, err)
	if len(product.Subscribers) != 2 || product.Subscribers[0].Product != product {
		t.Fatal("subscriber identity or duplicate")
	}
	unchanged, err := input.Save(ctx, records, p.ID)
	check(t, err)
	if !unchanged.UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatal("no-op wrote a timestamp")
	}
	pending := func(n int) {
		t.Helper()
		var count int
		check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&count))
		if n != count {
			t.Fatalf("got %d pending jobs, want %d", count, n)
		}
	}
	input.InventoryCount = 5
	tx, err := db.Begin(ctx)
	check(t, err)
	_, err = input.Save(ctx, pg.WrapTx(tx), p.ID)
	check(t, err)
	check(t, tx.Rollback(ctx))
	pending(0)
	var batchCount int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.batches").Scan(&batchCount))
	if batchCount != 0 {
		t.Fatal("rolled back restock left a batch")
	}
	p, err = input.Save(ctx, records, p.ID)
	check(t, err)
	pending(2)
	// A form opened before the restock no longer applies, regardless of
	// whether the operation or the form binder rejects the address.
	for _, emails := range [][]string{{"late@example.org"}, {"bad"}, {"first@example.org", "second@example.org"}} {
		w := b.request(t, "POST", "/products/1/subscribers", url.Values{"subscriber[email]": emails}, 303)
		if w.Header().Get("Location") != "/products/1" {
			t.Fatal(w.Header())
		}
	}
	count, err = inventory.Subscribers.Count(ctx, records)
	check(t, err)
	if count != 2 {
		t.Fatalf("stale forms changed the subscriber count to %d", count)
	}
	var batchID job.BatchID
	check(t, db.QueryRow(ctx, "SELECT batch_id FROM grail_jobs.pending LIMIT 1").Scan(&batchID))
	batch, err := jobadmin.Batch(ctx, records, batchID)
	check(t, err)
	if batch.Total != 2 || batch.Pending != 2 || batch.FinishedAt != nil {
		t.Fatal(batch)
	}
	input.InventoryCount = 7
	_, err = input.Save(ctx, records, p.ID)
	check(t, err)
	pending(2)
	if _, saveIfCurrentErr := input.SaveIfCurrent(ctx, records, p.ID, p.LockVersion); !errors.Is(saveIfCurrentErr, inventory.ErrStale) {
		t.Fatal("stale update", saveIfCurrentErr)
	}
	admin := job.Queue[any]("stockroom.restock")
	check(t, admin.Pause(ctx, records))
	if worked, deliverRestockErr := pollRestock(ctx, records, inventory.RestockMailer{}); deliverRestockErr != nil || worked {
		t.Fatal("paused mail", worked, deliverRestockErr)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=statement_timestamp()-interval '5 minutes' WHERE queue=$1", string(admin))
	check(t, err)
	stats, err := admin.Stats(ctx, records)
	check(t, err)
	if !stats.Paused || stats.Ready != 2 || !strings.HasPrefix(stats.HumanLatency(), "5 minutes") {
		t.Fatal(stats)
	}
	check(t, admin.Resume(ctx, records))
	var progress []job.Event
	observed := job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.BatchProgress || e.Kind == job.FinishBatch {
			progress = append(progress, e)
		}
	})
	for range 2 {
		worked, deliverRestockErr := pollRestock(observed, records, inventory.RestockMailer{})
		check(t, deliverRestockErr)
		if !worked {
			t.Fatal("no notification")
		}
	}
	if worked, deliverRestockErr := pollRestock(ctx, records, inventory.RestockMailer{}); deliverRestockErr != nil || worked {
		t.Fatal(worked, deliverRestockErr)
	}
	drained, err := admin.Stats(ctx, records)
	check(t, err)
	if drained.HumanLatency() != "0 seconds" || drained.Ready != 0 || stats.Latency == 0 {
		t.Fatal(drained, stats)
	}
	if len(progress) != 2 || progress[0].Kind != job.BatchProgress || progress[0].PendingJobs != 1 ||
		progress[1].Kind != job.FinishBatch || progress[1].BatchID != batchID || progress[1].CompletedJobs != 2 {
		t.Fatal(progress)
	}
	batch, err = jobadmin.Batch(ctx, records, batchID)
	check(t, err)
	if batch.Completed != 2 || batch.FinishedAt == nil || batch.Progress() != 100 {
		t.Fatal(batch)
	}
	letters, err := deliveries.All(ctx, records)
	check(t, err)
	if len(letters) != 2 || !strings.Contains(letters[0].Subject, "Tea") || letters[0].To[0].Address == letters[1].To[0].Address {
		t.Fatal(letters)
	}
	path := "/unsubscribe/" + product.Subscribers[0].Token
	b.request(t, "GET", path, nil, 200)
	b.request(t, "POST", path, url.Values{}, 303)
	input.InventoryCount = 0
	_, err = input.Save(ctx, records, p.ID)
	check(t, err)
	input.InventoryCount = 2
	p, err = input.Save(ctx, records, p.ID)
	check(t, err)
	pending(1)
	_, err = inventory.Products.Destroy(ctx, records, p.ID, p.LockVersion)
	check(t, err)
	localMail(t)
	t.Setenv("DATABASE_URL", db.Config().ConnString())
	check(t, run([]string{"work"}, io.Discard))
	pending(0)
	letters, err = deliveries.All(ctx, records)
	check(t, err)
	if len(letters) != 2 {
		t.Fatal("mailed deleted subscription")
	}
	for _, m := range letters {
		if !strings.Contains(string(m.HTML), "Unsubscribe</a>") || !strings.Contains(m.Body, "Unsubscribe: /unsubscribe/") {
			t.Fatal("missing captured alternative")
		}
	}
	var out bytes.Buffer
	check(t, run([]string{"mailbox"}, &out))
	reader, writer := io.Pipe()
	check(t, reader.Close())
	if err := run([]string{"mailbox"}, writer); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("mailbox output failure: %v", err)
	}
	var want strings.Builder
	for _, m := range letters {
		want.WriteString("To: " + m.To[0].Address + "\nSubject: " + m.Subject + "\n" + m.Body + "\n\n")
	}
	if out.String() != want.String() {
		t.Fatal("mailbox changed text or job order after adding rich parts")
	}
}

func TestPreviewWithoutDatabase(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	var out bytes.Buffer
	check(t, run([]string{"preview"}, &out))
	msg, err := mail.ReadMessage(&out)
	check(t, err)
	if msg.Header.Get("To") != "reader@example.org" || msg.Header.Get("Subject") != "Tea & coffee is back in stock" {
		t.Fatal(msg.Header)
	}
	if err := run([]string{"work"}, io.Discard); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatal(err)
	}
}

func TestStoreStartup(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.Postgres(t, os.DirFS("db/migrate")).Config().ConnString())
	t.Setenv("GRAIL_ENV", "")
	if err := run(nil, io.Discard); err == nil || !strings.Contains(err.Error(), "set GRAIL_ENV") {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_ENV", "test")
	t.Setenv("STORE_SECRET_KEY_BASE", "")
	t.Setenv("STORE_FALLBACK_SECRET_KEY_BASE", "old")
	t.Setenv("GRAIL_TRUSTED_PROXIES", "invalid")
	if err := run(nil, io.Discard); err == nil || !strings.Contains(err.Error(), "STORE_FALLBACK") {
		t.Fatal(err)
	}
}

func TestRetry(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	ctx := t.Context()
	q := job.Queue[string]("test")
	check(t, db.Transaction(ctx, func(tx record.Tx) error {
		return q.Enqueue(ctx, tx, "retry")
	}))
	run := func(ctx context.Context, tx record.Tx, id int64, payload string) error {
		if captureErr := deliveries.Capture(ctx, tx, id, mailer.Message{To: []mail.Address{{Address: "demo@example.org"}}, Subject: payload}); captureErr != nil {
			return captureErr
		}
		return errors.New("temporary failure")
	}
	poll, pollErr := q.HandleTx(run).Poll(db)
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	if _, workOneTxErr := poll(ctx); workOneTxErr == nil {
		t.Fatal("worker swallowed error")
	}
	letters, err := deliveries.All(ctx, db)
	check(t, err)
	if len(letters) != 0 {
		t.Fatal("partial delivery committed")
	}
	var attempts int
	check(t, record.ScanRow(ctx, db, "UPDATE grail_jobs.pending SET available_at=now() RETURNING attempts", nil, &attempts))
	if attempts != 1 {
		t.Fatal(attempts)
	}
	poll2, pollErr := q.HandleTx(func(ctx context.Context, tx record.Tx, id int64, payload string) error {
		return deliveries.Capture(ctx, tx, id, mailer.Message{To: []mail.Address{{Address: "demo@example.org"}}, Subject: payload})
	}).Poll(db)
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	worked, err := poll2(ctx)
	check(t, err)
	if !worked {
		t.Fatal("retry lost")
	}
	letters, err = deliveries.All(ctx, db)
	check(t, err)
	if len(letters) != 1 {
		t.Fatal(letters)
	}
}

func TestConcurrentRestock(t *testing.T) {
	t.Parallel()
	db := storeConn(t)
	records := pg.Wrap(db)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	other, err := pgx.ConnectConfig(ctx, db.Config().Copy())
	check(t, err)
	defer testcases.CloseContext(t, other)
	peer := pg.Wrap(other)
	p, err := (inventory.ProductInput{Name: "Tea"}).Save(ctx, records, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, p.ID, "test@example.org"))
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = (inventory.ProductInput{Name: "Tea", InventoryCount: 1}).Save(ctx, pg.WrapTx(tx), p.ID)
	check(t, err)
	pid := other.PgConn().PID()
	done := make(chan error, 1)
	go func() {
		_, saveErr := (inventory.ProductInput{Name: "Tea", InventoryCount: 2}).Save(ctx, peer, p.ID)
		done <- saveErr
	}()
	testdb.WaitForBlock(t, ctx, tx, pid, done)
	check(t, tx.Commit(ctx))
	check(t, <-done)
	var n int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&n))
	if n != 1 {
		t.Fatalf("got %d restock jobs, want one", n)
	}
	lock, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, lock)
	_, err = lock.Exec(ctx, "SELECT id FROM grail_jobs.pending FOR UPDATE")
	check(t, err)
	worked, err := pollRestock(ctx, peer, inventory.RestockMailer{})
	check(t, err)
	if worked {
		t.Fatal("processed a locked job")
	}
}

func TestScheduledAndBulkJobs(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	q := job.Queue[string]("reminders")
	due := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	check(t, db.Transaction(ctx, func(tx record.Tx) error {
		if err := q.EnqueueWith(ctx, tx, "later", job.Options{At: due}); err != nil {
			return err
		}
		return q.EnqueueAll(ctx, tx, []string{"one", "two"})
	}))
	var seen []string
	work := func(ctx context.Context, _ record.Tx, _ int64, msg string) error {
		e, ok := job.Current(ctx)
		if !ok || e.EnqueuedAt.IsZero() || (msg == "later" && e.ScheduledAt != due) || (msg != "later" && e.ScheduledAt != e.EnqueuedAt) {
			t.Fatal(msg, e)
		}
		seen = append(seen, msg)
		return nil
	}
	poll, err := q.HandleTx(work).Poll(db)
	check(t, err)
	for range 3 {
		_, err = poll(ctx)
		check(t, err)
	}
	if strings.Join(seen, ",") != "one,two" {
		t.Fatalf("ready jobs %v", seen)
	}
	jobtest.MakeDue(t, db, q)
	jobtest.Work(t, poll)
	if strings.Join(seen, ",") != "one,two,later" {
		t.Fatalf("due jobs %v", seen)
	}
}

func TestVersionedWrites(t *testing.T) {
	t.Parallel()
	records := storeDB(t)
	ctx := t.Context()
	p, err := inventory.Products.Create(ctx, records, inventory.Products.Name.Set("Tea"))
	check(t, err)
	same, err := inventory.Products.Update(ctx, records, p.ID, 0)
	check(t, err)
	if same.LockVersion != 0 || !same.UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatal(same)
	}
	if _, err = inventory.Products.Update(ctx, records, p.ID, 0, inventory.Products.LockVersion.Set(7)); err == nil {
		t.Fatal("accepted explicit version")
	}
	touched, err := inventory.Products.Touch(ctx, records, p.ID, 0)
	check(t, err)
	if touched.LockVersion != 1 || touched.Name != p.Name || touched.UpdatedAt.Before(p.UpdatedAt) {
		t.Fatal(touched)
	}
	_, err = inventory.Products.Update(ctx, records, p.ID, 0, inventory.Products.Name.Set("Coffee"))
	if !errors.Is(err, inventory.ErrStale) {
		t.Fatal(err)
	}
	_, err = inventory.Products.Update(ctx, records, p.ID, 0)
	if !errors.Is(err, inventory.ErrStale) {
		t.Fatal(err)
	}
	_, err = inventory.Products.Destroy(ctx, records, p.ID, 1)
	check(t, err)
	_, err = inventory.Products.Touch(ctx, records, p.ID, 1)
	if !errors.Is(err, inventory.ErrStale) {
		t.Fatal(err)
	}
}

func TestPublicStylesheet(t *testing.T) {
	t.Parallel()
	b := browser{handler: web.Routes(nil)}
	w := b.request(t, "GET", "/store.css", nil, 200)
	if len(b.cookies) != 0 || w.Header().Get("Cache-Control") == "no-store" {
		t.Fatal("asset went through form protection")
	}
	page := b.request(t, "GET", "/products/new", nil, 200)
	link := regexp.MustCompile(`href="(/assets/store-[a-f0-9]{24}\.css)"`).FindStringSubmatch(page.Body.String())
	if link == nil {
		t.Fatal("missing fingerprinted stylesheet", page.Body)
	}
	asset := b.request(t, "GET", link[1], nil, 200)
	if asset.Body.String() != w.Body.String() || !strings.Contains(asset.Header().Get("Cache-Control"), "immutable") || asset.Header().Get("Set-Cookie") != "" {
		t.Fatal(asset.Header())
	}
}

func TestRestockRetryPolicy(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { events = append(events, e) })
	var reports []report.Event
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { reports = append(reports, e) })
	input := inventory.ProductInput{Name: "Tea"}
	product, err := input.Save(ctx, db, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, db, product.ID, "customer@example.org"))
	input.InventoryCount = 1
	_, err = input.Save(ctx, db, product.ID)
	check(t, err)
	// Simulate a server-side serialization error inside the handler savepoint.
	_, err = db.Exec(ctx, `CREATE FUNCTION grail_jobs.interrupt_capture() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'retry restock' USING ERRCODE='40001'; END $$;
 CREATE TRIGGER interrupt_capture BEFORE INSERT ON grail_jobs.deliveries
 FOR EACH ROW EXECUTE FUNCTION grail_jobs.interrupt_capture()`)
	check(t, err)
	admin := job.Queue[any]("stockroom.restock")
	for attempt := 1; attempt <= 3; attempt++ {
		worked, deliverRestockErr := pollRestock(ctx, db, inventory.RestockMailer{})
		if !worked || deliverRestockErr == nil || !strings.Contains(deliverRestockErr.Error(), "retry restock") {
			t.Fatal(worked, deliverRestockErr)
		}
		stats, statsErr := admin.Stats(ctx, db)
		check(t, statsErr)
		if attempt < 3 {
			if stats.Scheduled != 1 {
				t.Fatal(stats)
			}
			jobtest.MakeDue(t, db, admin)
		} else if stats.Failed != 1 {
			t.Fatal(stats)
		}
	}
	if len(reports) != 3 {
		t.Fatal(len(reports))
	}
	for i, e := range reports {
		if e.Handled != (i < 2) || e.Source != "application.active_job" || e.Fields["attempt"] != fmt.Sprint(i+1) || e.Fields["queue"] != "stockroom.restock" || e.Fields["job_id"] == "" || len(e.Fields) != 3 {
			t.Fatal(e.Fields, e.Handled)
		}
	}
	letters, err := deliveries.All(ctx, db)
	check(t, err)
	if len(letters) != 0 {
		t.Fatal("failed attempts committed mail")
	}
	_, err = db.Exec(ctx, "DROP TRIGGER interrupt_capture ON grail_jobs.deliveries")
	check(t, err)
	failed, err := admin.Failures(ctx, db, 0, 1)
	check(t, err)
	if len(failed) != 1 || failed[0].Attempts != 3 {
		t.Fatal(failed)
	}
	count, err := admin.Retry(ctx, db, failed[0].ID)
	check(t, err)
	if count != 1 {
		t.Fatal(count)
	}
	worked, err := pollRestock(ctx, db, inventory.RestockMailer{})
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	letters, err = deliveries.All(ctx, db)
	check(t, err)
	if len(letters) != 1 || letters[0].To[0].Address != "customer@example.org" {
		t.Fatal(letters)
	}
	want := []job.EventKind{job.EnqueueAll,
		job.Claim, job.Started, job.RetryScheduled,
		job.Claim, job.Started, job.RetryScheduled,
		job.Claim, job.Started, job.Failed, job.BatchProgress,
		job.RetryFailures, job.Claim, job.Started, job.Completed}
	if len(events) != len(want) {
		t.Fatal(events)
	}
	for i, e := range events {
		if e.Kind != want[i] || e.Queue != "stockroom.restock" {
			t.Fatal(i, e)
		}
		if e.Kind == job.RetryScheduled && (e.Rule != "contention" || e.Wait <= 0) {
			t.Fatal(e)
		}
	}
	failedJob, progress, retry, delivered := events[9], events[10], events[11], events[14]
	if failedJob.EnqueuedAt.IsZero() || !failedJob.EnqueuedAt.After(events[3].EnqueuedAt) ||
		!failedJob.ScheduledAt.After(failedJob.EnqueuedAt) || delivered.EnqueuedAt != failedJob.EnqueuedAt || delivered.ScheduledAt != failedJob.ScheduledAt {
		t.Fatal("automatic retry should resubmit and manual replay should keep submission times", events)
	}
	if failedJob.Attempt != 3 || progress.BatchID == 0 || progress.BatchID != events[0].BatchID ||
		progress.FailedJobs != 1 || progress.Execution != failedJob.Execution || retry.Affected != 1 ||
		delivered.Attempt != 1 || delivered.JobID != failedJob.JobID || delivered.BatchID != 0 {
		t.Fatal(events)
	}
	// The restock has waited longer than the last attempt of an unrelated,
	// failing producer. One poll must reach the restock even on a busy worker.
	other, err := job.StartBatch(t.Context(), db, job.BatchOptions{OnFinish: job.BatchCallback{Queue: "unregistered", RequireProducer: true}}, nil)
	check(t, err)
	_, err = db.Exec(ctx, `UPDATE grail_jobs.batches SET started_at=now()-interval '5 minutes',
        callback_attempt=CASE WHEN id=$1 THEN now()-interval '2 minutes' END WHERE id IN ($1,$2)`, other, progress.BatchID)
	check(t, err)
	callbacks, callbackErr := job.BatchCallbacks(db, inventory.RestockCallback())
	check(t, callbackErr)
	worked, err = callbacks(ctx)
	check(t, err)
	if !worked || len(events) != len(want)+1 {
		t.Fatal(worked, events)
	}
	if finish := events[len(want)]; finish.Kind != job.FinishBatch || finish.BatchID != progress.BatchID || finish.FailedJobs != 1 || finish.JobID != 0 {
		t.Fatal(finish)
	}
	var priority int
	check(t, record.ScanRow(ctx, db, "SELECT priority FROM grail_jobs.pending WHERE queue='stockroom.restock_failed'", nil, &priority))
	if priority != -5 {
		t.Fatal(priority)
	}
	worked, err = pollRestockFailure(t.Context(), db)
	check(t, err)
	letters, err = deliveries.All(ctx, db)
	check(t, err)
	if !worked || len(letters) != 2 || letters[1].To[0].Address != "inventory@example.invalid" || letters[1].Subject != "Restock delivery failures for Tea" || !strings.Contains(letters[1].Body, "failed to deliver 1 notification out of 1") {
		t.Fatal(worked, letters)
	}
}

func TestFlashAcrossReplicas(t *testing.T) {
	t.Parallel()
	db := storeDB(t)
	old, next := strings.Repeat("a", 64), strings.Repeat("b", 64)
	first, err := storeRoutes(db, grailweb.App{}, old, "")
	check(t, err)
	second, err := storeRoutes(db, grailweb.App{}, next, old)
	check(t, err)
	b := browser{handler: first}
	b.request(t, "GET", "/products/new", nil, 200)
	create := func(name string) string {
		w := b.request(t, "POST", "/products", url.Values{"product[name]": {name}, "product[inventory_count]": {"2"}}, 303)
		return w.Header().Get("Location")
	}
	firstPath := create("Coffee")
	secondPath := create(strings.Repeat("<", 4096))
	b.handler = second
	if strings.Contains(b.request(t, "GET", firstPath, nil, 200).Body.String(), `role="status"`) {
		t.Fatal("another product received notice")
	}
	if !strings.Contains(b.request(t, "GET", secondPath, nil, 200).Body.String(), `role="status">Created product.`) {
		t.Fatal("missing bounded notice after key rotation")
	}
	thirdPath := create("Coffee")
	b.handler, err = storeRoutes(db, grailweb.App{}, next, "")
	check(t, err)
	if !strings.Contains(b.request(t, "GET", thirdPath, nil, 200).Body.String(), `role="status"`) {
		t.Fatal("new notice lost when retiring the old secret")
	}
	thirdPath = create("Espresso")
	if b.cookies["store_flash"] == nil || !b.cookies["store_flash"].HttpOnly {
		t.Fatal("missing HTTP-only flash cookie")
	}
	// #nosec G124 -- Corrupt only the value of the HTTP-only cookie received from the application.
	b.cookies["store_flash"].Value += "x"
	if strings.Contains(b.request(t, "GET", thirdPath, nil, 200).Body.String(), `role="status"`) {
		t.Fatal("forged flash")
	}
}

func TestStoreSecretConfiguration(t *testing.T) {
	t.Parallel()
	secret := strings.Repeat("a", 64)
	for _, pair := range [][2]string{{"", secret}, {secret, secret}, {"short", secret}, {secret, "short"}} {
		if _, err := storeRoutes(nil, grailweb.App{}, pair[0], pair[1]); err == nil || strings.Contains(err.Error(), secret) {
			t.Fatal("invalid secret configuration")
		}
	}
}

func TestRestockUsesReturnedCount(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storeDB(t)
	p, err := (inventory.ProductInput{Name: "Tea"}).Save(ctx, db, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, db, p.ID, "subscriber@example.org"))
	_, err = db.Exec(ctx, `CREATE FUNCTION adjust_stock() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		IF NEW.name = 'Reserved' THEN NEW.inventory_count := 0;
		ELSIF NEW.name = 'Released' THEN NEW.inventory_count := 2;
		END IF;
		RETURN NEW;
	END $$;
	CREATE TRIGGER adjust_stock BEFORE UPDATE ON products FOR EACH ROW EXECUTE FUNCTION adjust_stock()`)
	check(t, err)
	// The attempted restock is held. A later name-only edit releases stock.
	held, err := (inventory.ProductInput{Name: "Reserved", InventoryCount: 4}).Save(ctx, db, p.ID)
	check(t, err)
	var jobs int
	check(t, record.ScanRow(ctx, db, "SELECT count(*) FROM grail_jobs.pending", nil, &jobs))
	if jobs != 0 || held.InventoryCount != 0 || inventory.Products.Diff(&p, &held).Changed(inventory.Products.InventoryCount) {
		t.Fatal(held, jobs)
	}
	released, err := (inventory.ProductInput{Name: "Released"}).Save(ctx, db, p.ID)
	check(t, err)
	check(t, record.ScanRow(ctx, db, "SELECT count(*) FROM grail_jobs.pending", nil, &jobs))
	if jobs != 1 || released.InventoryCount != 2 {
		t.Fatal(released, jobs)
	}
}

func TestUnsubscribeErrorReporting(t *testing.T) {
	t.Parallel()
	db := storeConn(t)
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "support", func(_ context.Context, e report.Event) { events = append(events, e) })
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx = report.WithSubscriber(ctx, "log", report.Log(logger, "route"))
	tx, err := db.Begin(ctx)
	check(t, err)
	check(t, tx.Rollback(ctx))
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, "GET", "/unsubscribe/private-token?key=private-query", nil)
	req.Header.Set("Authorization", "Bearer private-auth")
	req.Header.Set("Cookie", "session=private-cookie")
	web.Routes(pg.WrapTx(tx)).ServeHTTP(w, req)
	if strings.Contains(logs.String(), "private") || !strings.Contains(logs.String(), `"route":"GET /unsubscribe/{token}"`) || !strings.Contains(logs.String(), `"handled":false`) {
		t.Fatal(logs.String())
	}
	if w.Code != 500 || len(events) != 1 || strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Code, len(events))
	}
	e := events[0]
	id := w.Header().Get("X-Request-ID")
	if e.Handled || !errors.Is(e.Err, pgx.ErrTxClosed) || e.Fields["route"] != "GET /unsubscribe/{token}" ||
		id == "" || e.Fields["request_id"] != id || len(e.Fields) != 2 {
		t.Fatal(e.Fields, e.Err)
	}
}

func TestSchemaSnapshotRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	migrated := testdb.Postgres(t, os.DirFS("db/migrate"))
	snapshot := filepath.Join(t.TempDir(), "schema.sql")
	check(t, (migrate.Runner{Connect: migratepg.Connect, URL: migrated.Config().ConnString(), Environment: "test"}).Dump(ctx, snapshot))

	restored := testdb.Postgres(t)
	runner := migrate.Runner{
		Connect: migratepg.Connect, URL: restored.Config().ConnString(),
		Environment: "test",
		Sources:     []fs.FS{os.DirFS("db/migrate")},
	}
	check(t, runner.Load(ctx, snapshot))
	status, err := runner.Status(ctx)
	check(t, err)
	if len(status) == 0 {
		t.Fatal("missing migrations")
	}
	for _, s := range status {
		if !s.Applied {
			t.Fatalf("restored snapshot missed migration %d (%s)", s.Version, s.Path)
		}
	}
	conn, err := restored.Acquire(ctx)
	check(t, err)
	defer conn.Release()
	tables, err := schemapg.Inspect(ctx, conn.Conn(), "public")
	check(t, err)
	want, err := storeSource(ctx, conn.Conn(), tables)
	check(t, err)
	got, err := os.ReadFile("inventory/records.gen.go")
	check(t, err)
	if !bytes.Equal(got, want) {
		t.Fatal("restored snapshot produces different generated records than migrated database")
	}

	// Catalog inspection cannot see a missing function called from a
	// PL/pgSQL body. Finish a real notification batch after the restore.
	db := pg.Wrap(conn.Conn())
	input := inventory.ProductInput{Name: "Tea"}
	product, err := input.Save(ctx, db, 0)
	check(t, err)
	const recipient = "reader@example.org"
	check(t, inventory.Subscribe(ctx, db, product.ID, recipient))
	input.InventoryCount = 1
	_, err = input.Save(ctx, db, product.ID)
	check(t, err)
	worked, err := pollRestock(ctx, db, inventory.RestockMailer{})
	check(t, err)
	letters, err := deliveries.All(ctx, db)
	check(t, err)
	batches, err := jobadmin.Batches(ctx, db, 0, 2)
	check(t, err)
	if !worked || len(letters) != 1 || letters[0].To[0].Address != recipient ||
		len(batches) != 1 || batches[0].FinishedAt == nil || batches[0].Completed != 1 {
		t.Fatal(worked, letters, batches)
	}
}

func TestUnsubscribeRotation(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit=%t", commit), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storeConn(t)
			records := pg.Wrap(db)
			p, err := inventory.Products.Create(ctx, records, inventory.Products.Name.Set("Tea"))
			check(t, err)
			s := inventory.Subscribers
			draft := s.New()
			if draft.Token != "" {
				t.Fatal("token generated before insert")
			}
			draft.Email = "reader@example.org"
			sub, err := inventory.Products.Subscribers.For(&p).Save(ctx, records, draft)
			check(t, err)
			path := "/unsubscribe/" + sub.Token
			b := browser{handler: web.Routes(records)}
			b.request(t, "GET", path, nil, 200)
			other, err := pgx.ConnectConfig(ctx, db.Config())
			check(t, err)
			defer testcases.CloseContext(t, other)
			tx, err := other.Begin(ctx)
			check(t, err)
			defer testdb.Rollback(t, tx)
			var replacement string
			check(t, tx.QueryRow(ctx, "UPDATE subscribers SET token=DEFAULT WHERE id=$1 RETURNING token", sub.ID).Scan(&replacement))
			if replacement == "" || replacement == sub.Token {
				t.Fatal("token did not change")
			}
			form := url.Values{"authenticity_token": {b.token}}
			req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for _, cookie := range b.cookies {
				req.AddCookie(cookie)
			}
			pid := db.PgConn().PID()
			done := make(chan int, 1)
			go func() {
				w := httptest.NewRecorder()
				b.handler.ServeHTTP(w, req)
				done <- w.Code
			}()
			testdb.WaitForBlock(t, ctx, tx, pid, done)
			if commit {
				check(t, tx.Commit(ctx))
			} else {
				check(t, tx.Rollback(ctx))
			}
			got := <-done
			row, err := s.Find(ctx, records, sub.ID)
			if !commit {
				if got != 303 || !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("after rollback: status %d, lookup error %v", got, err)
				}
				return
			}
			if got != 404 || err != nil || row.Token != replacement {
				t.Fatalf("after rotation: status %d, lookup error %v", got, err)
			}
			b.request(t, "GET", path, nil, 404)
			b.request(t, "GET", "/unsubscribe/"+replacement, nil, 200)
		})
	}
}

func pollRestock(ctx context.Context, db record.DB, m inventory.RestockMailer) (bool, error) {
	poll, err := m.RestockHandler(db).Poll(db)
	if err != nil {
		return false, err
	}
	return poll(ctx)
}

func pollRestockFailure(ctx context.Context, db record.DB) (bool, error) {
	poll, err := inventory.RestockFailureHandler().Poll(db)
	if err != nil {
		return false, err
	}
	return poll(ctx)
}
