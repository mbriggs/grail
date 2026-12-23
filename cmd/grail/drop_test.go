package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

// Synchronize with the server's actual rejection, before the CLI retries.
type dropTrace struct {
	onBusy   func()
	attempts int
}

func (d *dropTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(q.SQL, "DROP DATABASE ") {
		d.attempts++
	}
	return ctx
}

func (d *dropTrace) TraceQueryEnd(_ context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	var pg *pgconn.PgError
	if errors.As(q.Err, &pg) && pg.Code == "55006" && d.attempts == 1 && d.onBusy != nil {
		d.onBusy()
	}
}

func TestDropRetry(t *testing.T) {
	t.Parallel()
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL to run PostgreSQL integration tests")
	}
	for _, env := range []string{"development", "production"} {
		t.Run(env, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			base, err := url.Parse(raw)
			check(err)
			name := "retry_" + strings.ToLower(rand.Text())
			base.Path = "/" + name
			base.RawPath = ""
			params := base.Query()
			params.Del("dbname")
			params.Del("database")
			base.RawQuery = params.Encode()
			r := migrate.Runner{Connect: migratepg.Connect, URL: base.String(), Environment: "development"}
			cfg, err := pgx.ParseConfig(r.URL)
			check(err)
			if cfg.Database != name {
				t.Fatal("unexpected target database")
			}
			cfg.Database = "postgres"
			trace := new(dropTrace)
			cfg.Tracer = trace
			admin, err := pgx.ConnectConfig(ctx, cfg)
			check(err)
			defer testcases.CloseContext(t, admin)
			_, err = admin.Exec(ctx, "CREATE DATABASE "+quote(name))
			check(err)
			defer func() {
				_, execErr := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quote(name))
				if execErr != nil {
					t.Error(execErr)
				}
			}()
			client, err := pgx.Connect(ctx, r.URL)
			check(err)
			defer testcases.CloseContext(t, client)
			_, err = client.Exec(ctx, "CREATE TABLE public.grail_metadata(key text primary key,value text); INSERT INTO public.grail_metadata VALUES ('environment','development')")
			check(err)
			busy := false
			trace.onBusy = func() {
				busy = true
				_, execErr := client.Exec(ctx, "UPDATE public.grail_metadata SET value=$1 WHERE key='environment'", env)
				check(execErr)
				check(client.Close(ctx))
			}
			err = dropDatabase(ctx, admin, name, r)
			if !busy {
				t.Fatalf("missing busy response: %v", err)
			}
			change := env != r.Environment
			if change {
				if err == nil || !strings.Contains(err.Error(), `cannot drop "production"`) || trace.attempts != 1 {
					t.Fatalf("unsafe retry: %v after %d attempts", err, trace.attempts)
				}
			} else if err != nil || trace.attempts != 2 {
				t.Fatalf("retry: %v after %d attempts", err, trace.attempts)
			}
			var exists bool
			check(admin.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_database WHERE datname=$1)", name).Scan(&exists))
			if exists != change {
				t.Fatalf("database exists=%v after retry", exists)
			}
		})
	}
}
