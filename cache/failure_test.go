package cache_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestSolidCacheFailsafe(t *testing.T) {
	t.Parallel()
	solid, rails := testcases.Reference(t, "GRAIL_SOLID_CACHE_ROOT"), testcases.Reference(t, "GRAIL_RAILS_ROOT")
	out, err := testcases.Ruby(t.Context(), "-I"+filepath.Join(solid, "lib"), "-I"+filepath.Join(rails, "activesupport/lib"), "-I"+filepath.Join(rails, "activemodel/lib"), "-I"+filepath.Join(rails, "activerecord/lib"), "testdata/failsafe.rb").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "checked 9 calls across 6 failures" {
		t.Fatalf("Solid Cache: %v %s", err, out)
	}
}

func TestPostgresCacheFailures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, cache.Migrations())
	healthy := cache.Store{DB: pg.Wrap(db)}
	check(t, healthy.Set(ctx, "k", []byte("original"), time.Hour))
	for _, fault := range []string{"disconnect", "lock timeout", "statement timeout", "cancel"} {
		t.Run(fault, func(t *testing.T) {
			conn, err := db.Acquire(ctx)
			check(t, err)
			defer conn.Release()
			store := cache.Store{DB: pg.Wrap(conn)}
			work, cancel := context.WithCancel(ctx)
			defer cancel()
			var code string
			switch fault {
			case "disconnect":
				// Terminate the held backend from a separate session. The
				// first call encounters the disconnect and later calls see
				// the closed connection.
				var terminated bool
				check(t, db.QueryRow(ctx, "SELECT pg_terminate_backend($1, 5000)", conn.Conn().PgConn().PID()).Scan(&terminated))
				if !terminated {
					t.Fatal("backend not terminated")
				}
			case "cancel":
				cancel()
			default:
				tx, err := db.Begin(ctx)
				check(t, err)
				defer testdb.RollbackContext(ctx, t, tx)
				_, err = tx.Exec(ctx, "LOCK TABLE grail_cache.entries, grail_cache.counters IN ACCESS EXCLUSIVE MODE")
				check(t, err)
				setting := "lock_timeout"
				code = "55P03"
				if fault == "statement timeout" {
					setting = "statement_timeout"
					code = "57014"
				}
				_, err = conn.Exec(ctx, "SET "+setting+"='20ms'")
				check(t, err)
				defer func() {
					if _, resetErr := conn.Exec(ctx, "RESET "+setting); resetErr != nil {
						t.Error(resetErr)
					}
				}()
			}
			for _, kind := range []cache.EventKind{
				cache.Read, cache.ReadMulti, cache.Exists, cache.Write, cache.WriteMulti,
				cache.Delete, cache.DeleteMulti, cache.Clear, cache.Increment, cache.Decrement,
				cache.Prune, cache.Fetch, cache.FetchMulti,
			} {
				t.Run(string(kind), func(t *testing.T) {
					var events []cache.Event
					observed := cache.WithObserver(work, func(_ context.Context, e cache.Event) { events = append(events, e) })
					err := cacheFailure(t, observed, store, kind)
					if err == nil {
						t.Fatal("cache failure suppressed")
					}
					if code != "" {
						var pg *pgconn.PgError
						if !errors.As(err, &pg) || pg.Code != code {
							t.Fatalf("want %s, got %v", code, err)
						}
					}
					if fault == "disconnect" && !conn.Conn().IsClosed() {
						t.Fatalf("expected connection loss, got %v", err)
					}
					if fault == "cancel" && !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
					want, during := kind, cache.EventKind("")
					if kind == cache.Fetch {
						want, during = cache.Read, cache.Fetch
					} else if kind == cache.FetchMulti {
						want, during = cache.ReadMulti, cache.FetchMulti
					}
					if len(events) != 1 || !events[0].Failed || events[0].Kind != want || events[0].During != during || events[0].Affected != 0 || events[0].Hits != 0 {
						t.Fatal(events)
					}
				})
			}
		})
		value, found, err := healthy.Get(ctx, "k")
		if err != nil || !found || string(value) != "original" {
			t.Fatal(fault, string(value), found, err)
		}
	}
}

func cacheFailure(t *testing.T, ctx context.Context, p cache.Store, kind cache.EventKind) error {
	t.Helper()
	switch kind {
	case cache.Exists:
		hit, err := p.Exists(ctx, "k")
		if hit {
			t.Fatal("reported a hit despite failed lookup")
		}
		return err
	case cache.Read:
		value, hit, err := p.Get(ctx, "k")
		if hit || value != nil {
			t.Fatal(hit, value)
		}
		return err
	case cache.ReadMulti:
		values, err := p.GetMulti(ctx, "k", "b")
		if len(values) != 0 {
			t.Fatal(values)
		}
		return err
	case cache.Write:
		return p.Set(ctx, "k", []byte("replacement"), time.Hour)
	case cache.WriteMulti:
		return p.SetMulti(ctx, map[string][]byte{"k": []byte("replacement")}, time.Hour)
	case cache.Delete:
		deleted, err := p.Delete(ctx, "k")
		if deleted {
			t.Fatal("reported deletion")
		}
		return err
	case cache.DeleteMulti:
		n, err := p.DeleteMulti(ctx, "k", "b")
		if n != 0 {
			t.Fatal(n)
		}
		return err
	case cache.Clear:
		n, err := p.Clear(ctx)
		if n != 0 {
			t.Fatal(n)
		}
		return err
	case cache.Increment:
		n, err := p.Increment(ctx, "k", time.Hour)
		if n != 0 {
			t.Fatal(n)
		}
		return err
	case cache.Decrement:
		n, err := p.Decrement(ctx, "k", time.Hour)
		if n != 0 {
			t.Fatal(n)
		}
		return err
	case cache.Prune:
		n, err := p.Prune(ctx, cache.Limits{MaxAge: time.Hour}, 1)
		if n != 0 {
			t.Fatal(n)
		}
		return err
	case cache.Fetch:
		_, err := p.Fetch(ctx, "k", cache.FetchOptions{}, func(context.Context) ([]byte, error) {
			t.Error("loader ran despite failed read")
			return nil, nil
		})
		return err
	case cache.FetchMulti:
		values, err := p.FetchMulti(ctx, []string{"k", "b"}, cache.FetchOptions{}, func(context.Context, string) ([]byte, error) {
			t.Error("loader ran despite failed multi-read")
			return nil, nil
		})
		if len(values) != 0 {
			t.Fatal(values)
		}
		return err
	case cache.FetchHit, cache.Generate, cache.LeaseWait:
		t.Fatalf("%s is an internal fetch event", kind)
	}
	t.Fatal(kind)
	return nil
}

// A failed increment does not tell the caller whether a retry would double count.
func TestLostCounterReply(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, cache.Migrations())
	cfg := db.Config().ConnConfig
	// Send the statement and parameters together. Dropping a separate
	// prepare reply would prevent the write from reaching the server.
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	drop := testdb.DropNextReply(cfg)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	check(t, err)
	defer testcases.CloseContext(t, conn)
	var events []cache.Event
	work := cache.WithObserver(ctx, func(_ context.Context, e cache.Event) { events = append(events, e) })
	drop.Store(true)
	n, err := (cache.Store{DB: pg.Wrap(conn)}).Increment(work, "hits", time.Hour)
	if drop.Load() || err == nil || n != 0 || !conn.IsClosed() {
		t.Fatal("lost reply", n, err)
	}
	if len(events) != 1 || events[0].Kind != cache.Increment || !events[0].Failed || events[0].Affected != 0 {
		t.Fatal(events)
	}
	value, hit, err := (cache.Store{DB: pg.Wrap(db)}).ReadCounter(ctx, "hits")
	if err != nil || !hit || value != 1 {
		t.Fatal("committed counter", value, hit, err)
	}
}
