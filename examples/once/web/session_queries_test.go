package web_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/web/webtest"
	"modernc.org/sqlite"
)

// Count application statements, including transaction boundaries, without
// recording credentials or installing a global SQLite hook.
type queryCounter struct {
	driver.Connector
	count atomic.Int64
}

type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type countedConn struct {
	sqliteConn
	counter *queryCounter
}

func (q *queryCounter) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := q.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return countedConn{conn.(sqliteConn), q}, nil
}

func (c countedConn) Unwrap() driver.Conn { return c.sqliteConn }

func (c countedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.counter.count.Add(1)
	return c.sqliteConn.QueryContext(ctx, query, args)
}

func (c countedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.counter.count.Add(1)
	return c.sqliteConn.ExecContext(ctx, query, args)
}

func (c countedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.sqliteConn.BeginTx(ctx, opts)
	if err == nil {
		c.counter.count.Add(2) // BEGIN and the matching COMMIT or ROLLBACK
	}
	return tx, err
}

func TestSessionQueries(t *testing.T) {
	db, _, _ := twoReaders(t)
	var file string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file); err != nil {
		t.Fatal(err)
	}
	dsn := url.URL{Scheme: "file", Path: file, RawQuery: "mode=rw&_pragma=foreign_keys(1)&_txlock=immediate"}
	base, err := sqlite.NewConnector(dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	q := &queryCounter{Connector: base}
	pool := sql.OpenDB(q)
	defer pool.Close()
	app, err := web.Routes(pool)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, app, "https://shop.example")
	check := func(step string, want int64) {
		t.Helper()
		if got := q.count.Swap(0); got != want {
			t.Errorf("%s used %d statements, want %d", step, got, want)
		}
	}
	q.count.Store(0)
	page := client.Get("/session/new", 200)
	check("form", 1)
	form := url.Values{"email_address": {"ada@example.org"}, "password": {"wrong"}, "authenticity_token": {webtest.Token(t, page)}}
	client.Post("/session", form, 401)
	check("rejection", 3)
	form.Set("password", "secret123456")
	client.Post("/session", form, 302)
	check("login", 5)
	client.Get("/session", 200)
	check("account", 2)
}
