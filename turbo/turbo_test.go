package turbo_test

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/actioncable/cabletest"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/turbo"
	"github.com/mbriggs/grail/web"
	_ "modernc.org/sqlite"
)

const secret = "0123456789abcdef0123456789abcdef"

const (
	row    web.View[helper.Base, string]        = "row"
	unsafe web.View[web.RequestHelpers, string] = "unsafe"
)

type shop struct {
	db      record.DB
	views   web.PinnedViews
	streams *turbo.Streams[string]
	reviews turbo.Stream[int64]
	news    turbo.Stream[string]
	checked func(viewer string) // Runs before each access rule.
	url     string
}

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func viewer(r *http.Request) string {
	c, err := r.Cookie("viewer")
	if err != nil {
		return ""
	}
	return c.Value
}

func open(t *testing.T) record.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shop.sqlite3")
	check(t, migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}.Migrate(t.Context()))
	pool, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	check(t, err)
	t.Cleanup(func() { testcases.Close(t, pool) })
	_, err = pool.ExecContext(t.Context(), `CREATE TABLE viewers(token text PRIMARY KEY, product integer);
		INSERT INTO viewers VALUES('ann',7),('bob',7),('cat',8),('dee',7)`)
	check(t, err)
	return sqlite.Wrap(pool)
}

func newShop(t *testing.T) *shop {
	t.Helper()
	s := &shop{db: open(t)}
	streams, err := turbo.New(turbo.Config[string]{
		DB: s.db, Secret: secret,
		Session: viewer,
		Check: func(ctx context.Context, token string) (string, error) {
			found, err := s.exists(ctx, "SELECT count(*) FROM viewers WHERE token=$1", token)
			if err == nil && !found {
				err = actioncable.ErrUnauthorized
			}
			return token, err
		},
		CheckInterval: 10 * time.Millisecond,
	})
	check(t, err)
	s.streams = streams
	s.reviews, err = streams.Private("reviews", func(ctx context.Context, viewer string, product int64) (bool, error) {
		if s.checked != nil {
			s.checked(viewer)
		}
		return s.exists(ctx, "SELECT count(*) FROM viewers WHERE token=$1 AND product=$2", viewer, product)
	})
	check(t, err)
	s.news, err = streams.Public[string]("news")
	check(t, err)
	views, err := web.LoadViews(fstest.MapFS{
		"row.html.grail":    {Data: []byte(`<li>{{ data }}</li>`)},
		"unsafe.html.grail": {Data: []byte(`<li>{{ data }}</li>`)},
	}, row, unsafe)
	check(t, err)
	s.views = views.Snapshot()
	mux := http.NewServeMux()
	mux.Handle("GET /cable", streams)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if err := streams.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	s.url = server.URL + "/cable"
	return s
}

func (s *shop) exists(ctx context.Context, query string, args ...any) (bool, error) {
	var n int
	err := record.ScanRow(ctx, s.db, query, args, &n)
	return n > 0, err
}

func (s *shop) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := s.db.Exec(t.Context(), query, args...)
	check(t, err)
}

func (s *shop) write(ctx context.Context, f func(record.Tx) error) error {
	_, err := record.Transaction(ctx, s.db, func(tx record.Tx) (struct{}, error) { return struct{}{}, f(tx) })
	return err
}

func (s *shop) add(t *testing.T, to turbo.Audience, text string) {
	t.Helper()
	check(t, s.write(t.Context(), func(tx record.Tx) error {
		return to.Append(t.Context(), tx, s.views, "list", row, text)
	}))
}

func (s *shop) dial(t *testing.T, viewer string) *cabletest.Client {
	t.Helper()
	// #nosec G124 -- The test server uses plain HTTP.
	c := cabletest.Dial(t, http.DefaultClient, s.url, &http.Cookie{Name: "viewer", Value: viewer})
	if f := c.Read(); f.Type != "welcome" {
		t.Fatal(f)
	}
	return c
}

func identifier(t *testing.T, to turbo.Audience) string {
	t.Helper()
	channel, name, err := to.SignedStream()
	check(t, err)
	raw, err := json.Marshal(map[string]string{"channel": channel, "signed_stream_name": name}, json.Deterministic(true))
	check(t, err)
	return string(raw)
}

func join(t *testing.T, c *cabletest.Client, to turbo.Audience, want string) {
	t.Helper()
	c.Subscribe(identifier(t, to))
	if f := c.Read(); f.Type != want {
		t.Fatalf("got %+v, want %s", f, want)
	}
}

func received(t *testing.T, c *cabletest.Client, want string) {
	t.Helper()
	var html string
	f := c.Read()
	if err := json.Unmarshal(f.Message, &html); err != nil || html != want {
		t.Fatalf("got %+v %q, want %q", f, html, want)
	}
}

func appended(text string) string {
	return `<turbo-stream action="append" target="list"><template><li>` + text + `</li></template></turbo-stream>`
}

func TestBroadcastFollowsTransaction(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	ctx := t.Context()
	seven := s.reviews.For(7)
	ann := s.dial(t, "ann")
	join(t, ann, seven, "confirm_subscription")

	rollback := errors.New("rejected write")
	if err := s.write(ctx, func(tx record.Tx) error {
		return errors.Join(seven.Append(ctx, tx, s.views, "list", row, "never"), rollback)
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	// Every reader's connection would end if this committed.
	if err := s.write(ctx, func(tx record.Tx) error { return seven.Append(ctx, tx, s.views, "list", row, "caf\xe9") }); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Error("invalid text:", err)
	}
	for name, send := range map[string]func(record.Tx) error{
		"request helpers": func(tx record.Tx) error { return seven.Append(ctx, tx, s.views, "list", unsafe, "x") },
		"too large": func(tx record.Tx) error {
			return seven.Append(ctx, tx, s.views, "list", row, strings.Repeat("x", turbo.MaxBroadcast))
		},
		"large target":   func(tx record.Tx) error { return seven.Remove(ctx, tx, strings.Repeat("x", turbo.MaxBroadcast)) },
		"no target":      func(tx record.Tx) error { return seven.Remove(ctx, tx, "") },
		"no transaction": func(record.Tx) error { return seven.Remove(ctx, nil, "x") },
		"zero audience":  func(tx record.Tx) error { return turbo.Audience{}.Remove(ctx, tx, "x") },
		"undeclared":     func(tx record.Tx) error { return turbo.Stream[int64]{}.For(7).Remove(ctx, tx, "x") },
	} {
		if err := s.write(ctx, send); err == nil {
			t.Error("accepted", name)
		}
	}
	s.add(t, s.reviews.For(8), "another product")
	s.add(t, seven, "<b>")
	received(t, ann, appended("&lt;b&gt;"))

	check(t, s.write(ctx, func(tx record.Tx) error {
		return errors.Join(
			seven.Prepend(ctx, tx, s.views, "list", row, "a"),
			seven.Before(ctx, tx, s.views, "list", row, "a"),
			seven.After(ctx, tx, s.views, "list", row, "a"),
			seven.Replace(ctx, tx, s.views, "list", row, "a"),
			seven.Update(ctx, tx, s.views, "list", row, "a"),
			seven.Remove(ctx, tx, `a"b`),
			seven.Reload(ctx, tx, "panel"))
	}))
	for _, action := range []string{"prepend", "before", "after", "replace", "update"} {
		received(t, ann, strings.Replace(appended("a"), "append", action, 1))
	}
	received(t, ann, `<turbo-stream action="remove" target="a&#34;b"></turbo-stream>`)
	received(t, ann, `<turbo-stream action="reload" target="panel"></turbo-stream>`)
}

func TestAccess(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	ann, bob, cat, guest := s.dial(t, "ann"), s.dial(t, "bob"), s.dial(t, "cat"), s.dial(t, "")
	seven, news := s.reviews.For(7), s.news.For("all")

	join(t, ann, seven, "confirm_subscription")
	join(t, ann, news, "confirm_subscription")
	join(t, bob, seven, "confirm_subscription")
	join(t, cat, seven, "reject_subscription")
	join(t, guest, news, "confirm_subscription")

	// Losing one product ends one stream. The messages were already queued.
	check(t, s.write(t.Context(), func(tx record.Tx) error {
		if _, err := tx.Exec(t.Context(), "UPDATE viewers SET product=8 WHERE token='ann'"); err != nil {
			return err
		}
		return errors.Join(
			seven.Append(t.Context(), tx, s.views, "list", row, "one"),
			seven.Append(t.Context(), tx, s.views, "list", row, "two"))
	}))
	if f := ann.Read(); f.Type != "reject_subscription" {
		t.Fatal(f)
	}
	received(t, bob, appended("one"))
	received(t, bob, appended("two"))
	s.add(t, news, "sale")
	received(t, ann, appended("sale"))
	received(t, guest, appended("sale"))

	// Signing out ends the connection for good before the next change.
	s.exec(t, "DELETE FROM viewers WHERE token='bob'")
	s.add(t, seven, "secret")
	if f := bob.Read(); f.Type != "disconnect" || f.Reconnect {
		t.Fatal(f)
	}
}

func TestStreamNames(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	other, err := turbo.New(turbo.Config[string]{DB: s.db, Secret: strings.ToUpper(secret)})
	check(t, err)
	forged, err := other.Public[string]("news")
	check(t, err)
	same, err := turbo.New(turbo.Config[string]{DB: s.db, Secret: secret})
	check(t, err)
	unknown, err := same.Public[string]("retired")
	check(t, err)
	// A deployment may change a key's type while pages stay open.
	changed, err := same.Public[string]("reviews")
	check(t, err)
	c := s.dial(t, "ann")
	for _, audience := range []turbo.Audience{forged.For("all"), unknown.For("all"), changed.For("seven")} {
		join(t, c, audience, "reject_subscription")
	}
	join(t, c, s.news.For("all"), "confirm_subscription")

	for name, err := range map[string]error{
		"twice":    second(s.streams.Public[string]("news")),
		"bad name": second(s.streams.Public[string]("My News")),
		"no rule":  second(s.streams.Private[string]("private", nil)),
		"no check": second(same.Private("private", func(context.Context, string, string) (bool, error) { return true, nil })),
		"secret":   second(turbo.New(turbo.Config[string]{DB: s.db, Secret: "short"})),
		"previous": second(turbo.New(turbo.Config[string]{DB: s.db, Secret: secret, Previous: []string{""}})),
		"negative": second(turbo.New(turbo.Config[string]{DB: s.db, Secret: secret, MaxPerIP: -1})),
	} {
		if err == nil {
			t.Error("accepted", name)
		}
	}
	if _, _, err := (turbo.Audience{}).SignedStream(); err == nil {
		t.Error("signed a zero audience")
	}
}

func second[T any](_ T, err error) error { return err }

// A page stays open across a change of secret.
func TestSecretRotation(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	previous, err := turbo.New(turbo.Config[string]{DB: s.db, Secret: strings.ToUpper(secret)})
	check(t, err)
	old, err := previous.Public[string]("news")
	check(t, err)
	rotated, err := turbo.New(turbo.Config[string]{DB: s.db, Secret: secret, Previous: []string{strings.ToUpper(secret)}})
	check(t, err)
	now, err := rotated.Public[string]("news")
	check(t, err)
	server := httptest.NewServer(rotated)
	t.Cleanup(server.Close)
	t.Cleanup(func() { check(t, rotated.Shutdown(context.WithoutCancel(t.Context()))) })
	c := cabletest.Dial(t, http.DefaultClient, server.URL)
	if f := c.Read(); f.Type != "welcome" {
		t.Fatal(f)
	}
	join(t, c, old.For("all"), "confirm_subscription")
	// Only the new secret signs.
	join(t, s.dial(t, ""), now.For("all"), "confirm_subscription")
}

type tenantKey struct {
	tenant int64
	Room   int64
}

// Keys that JSON cannot tell apart would share an audience.
func TestStreamKeys(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	hidden, err := s.streams.Public[tenantKey]("rooms")
	check(t, err)
	loose, err := s.streams.Public[any]("loose")
	check(t, err)
	exported, err := s.streams.Public[struct{ Tenant, Room int64 }]("shared")
	check(t, err)
	for name, audience := range map[string]turbo.Audience{
		"unexported field": hidden.For(tenantKey{tenant: 1, Room: 5}),
		"interface":        loose.For(int64(7)),
		"long":             s.news.For(strings.Repeat("x", 2000)),
	} {
		if _, _, err := audience.SignedStream(); err == nil {
			t.Error("accepted", name)
		}
	}
	if _, _, err := exported.For(struct{ Tenant, Room int64 }{1, 5}).SignedStream(); err != nil {
		t.Fatal(err)
	}
}

// Nothing is sent here. The regular check alone must end the connection.
func TestIdleSignOut(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.streams.SetHeartbeat(10 * time.Millisecond)
	ann, bob, guest := s.dial(t, "ann"), s.dial(t, "bob"), s.dial(t, "")
	join(t, ann, s.reviews.For(7), "confirm_subscription")
	join(t, guest, s.news.For("all"), "confirm_subscription")
	join(t, bob, s.reviews.For(8), "reject_subscription")
	s.exec(t, "DELETE FROM viewers")
	if f := ann.Read(); f.Type != "disconnect" || f.Reconnect {
		t.Fatal(f)
	}
	// Neither holds a private stream any more, so sign-out does not concern them.
	time.Sleep(100 * time.Millisecond)
	for _, c := range []*cabletest.Client{bob, guest} {
		join(t, c, s.news.For("later"), "confirm_subscription")
	}
}

// Access can end between two messages of one batch.
func TestRevokedBetweenDeliveries(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	calls := 0
	s.checked = func(string) {
		if calls++; calls == 3 { // Subscription, first message, second message.
			s.exec(t, "UPDATE viewers SET product=8 WHERE token='ann'")
		}
	}
	ann := s.dial(t, "ann")
	seven := s.reviews.For(7)
	join(t, ann, seven, "confirm_subscription")
	check(t, s.write(t.Context(), func(tx record.Tx) error {
		return errors.Join(
			seven.Append(t.Context(), tx, s.views, "list", row, "one"),
			seven.Append(t.Context(), tx, s.views, "list", row, "two"))
	}))
	received(t, ann, appended("one"))
	if f := ann.Read(); f.Type != "reject_subscription" {
		t.Fatal(f)
	}
}
