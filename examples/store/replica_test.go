package main

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/web"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// Never pause replay on a supplied cluster. Both servers and their Unix
// sockets live in a private directory, independent of the harness database.
func stockroomPair(t *testing.T, ctx context.Context) (*pgx.Conn, *pgx.Conn) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "grail-replica-")
	check(t, err)
	retain := false
	t.Cleanup(func() {
		if retain {
			return
		}
		if removeErr := os.RemoveAll(root); removeErr != nil {
			t.Error(removeErr)
		}
	})
	run := func(tool string, args ...string) {
		t.Helper()
		if tool != "pg_ctl" && tool != "initdb" && tool != "pg_basebackup" {
			t.Fatalf("unexpected PostgreSQL tool %q", tool)
		}
		// #nosec G204 -- Only the three programs above run, with private data and socket directories.
		cmd := exec.CommandContext(ctx, tool, args...)
		cmd.WaitDelay = 5 * time.Second
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("%s: %v\n%s", tool, runErr, out)
		}
	}
	files, err := os.OpenRoot(root)
	check(t, err)
	t.Cleanup(func() {
		if closeErr := files.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	start := func(dir string) *pgx.Conn {
		t.Helper()
		socket := dir + ".socket"
		check(t, os.Mkdir(socket, 0700))
		log := dir + ".log"
		t.Cleanup(func() {
			if _, err := os.Stat(filepath.Join(dir, "postmaster.pid")); err == nil {
				shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				stop := exec.CommandContext(shutdown, "pg_ctl", "-D", ".", "-m", "immediate", "-w", "stop")
				stop.Dir = dir
				if out, stopErr := stop.CombinedOutput(); stopErr != nil {
					retain = true
					t.Errorf("stop %s: %v %s", dir, stopErr, out)
				}
			}
			if t.Failed() {
				out, readErr := files.ReadFile(filepath.Base(log))
				if readErr != nil {
					t.Log(readErr)
				} else {
					t.Log(string(out))
				}
			}
		})
		run("pg_ctl", "-D", dir, "-l", log, "-o", "-k "+socket+" -h '' -p 5432", "-w", "start")
		conn, err := pgx.Connect(ctx, "postgres://grail@/postgres?port=5432&sslmode=disable&host="+socket)
		check(t, err)
		t.Cleanup(func() {
			shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if closeErr := conn.Close(shutdown); closeErr != nil {
				t.Error(closeErr)
			}
		})
		return conn
	}
	primary, standby := filepath.Join(root, "primary"), filepath.Join(root, "standby")
	run("initdb", "--no-sync", "-D", primary, "-U", "grail", "-A", "trust", "-E", "UTF8", "--locale=C")
	writer := start(primary)
	check(t, (migrate.Runner{Connect: migratepg.Connect, URL: writer.Config().ConnString(), Sources: []fs.FS{os.DirFS("db/migrate")}}).Migrate(ctx))
	run("pg_basebackup", "-D", standby, "-h", writer.Config().Host, "-p", "5432", "-U", "grail", "-R", "--checkpoint=fast", "--no-sync")
	return writer, start(standby)
}

func TestStockroomReplicaLag(t *testing.T) {
	if os.Getenv("GRAIL_TEST_URL") == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	writer, reader := stockroomPair(t, ctx)
	primary, replica := pg.Wrap(writer), pg.Wrap(reader)
	wait := func(condition string, args ...any) {
		t.Helper()
		for {
			var ready bool
			if err := reader.QueryRow(ctx, "SELECT coalesce("+condition+",false)", args...).Scan(&ready); err != nil {
				t.Fatal(condition, err)
			}
			if ready {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	fence := func() string {
		t.Helper()
		var lsn string
		check(t, writer.QueryRow(ctx, "SELECT pg_current_wal_flush_lsn()::text").Scan(&lsn))
		return lsn
	}
	input := inventory.ProductInput{Name: "Tea"}
	product, err := input.Save(ctx, primary, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, primary, product.ID, "buyer@example.org"))
	wait("pg_last_wal_replay_lsn() >= $1::pg_lsn", fence())
	read := func(db record.DB, count int32, version int64, jobs int) inventory.Product {
		t.Helper()
		row, findErr := inventory.Products.Find(ctx, db, product.ID)
		check(t, findErr)
		var pending int
		check(t, record.ScanRow(ctx, db, "SELECT count(*) FROM grail_jobs.pending WHERE queue='stockroom.restock'", nil, &pending))
		if row.InventoryCount != count || row.LockVersion != version || pending != jobs {
			t.Fatalf("got stock %d version %d jobs %d, want %d %d %d", row.InventoryCount, row.LockVersion, pending, count, version, jobs)
		}
		return row
	}
	old := read(replica, 0, 0, 0)
	_, err = inventory.Products.Update(ctx, replica, old.ID, old.LockVersion, inventory.Products.InventoryCount.Set(1))
	var violation *pgconn.PgError
	if !errors.As(err, &violation) || violation.Code != "25006" {
		t.Fatalf("standby allowed write or unexpected failure: %v", err)
	}
	_, err = reader.Exec(ctx, "SELECT pg_wal_replay_pause()")
	check(t, err)
	_, err = writer.Exec(ctx, "CHECKPOINT")
	check(t, err)
	wait("pg_get_wal_replay_pause_state()='paused'")
	input.InventoryCount = 7
	abort := errors.New("cancel restock")
	err = primary.Transaction(ctx, func(tx record.Tx) error {
		if _, saveIfCurrentErr := input.SaveIfCurrent(ctx, tx, old.ID, old.LockVersion); saveIfCurrentErr != nil {
			return saveIfCurrentErr
		}
		read(tx, 7, 1, 1)
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	read(primary, 0, 0, 0)
	input.InventoryCount = 4
	_, err = input.SaveIfCurrent(ctx, primary, old.ID, old.LockVersion)
	check(t, err)
	committed := fence()
	wait("pg_last_wal_receive_lsn() >= $1::pg_lsn", committed)
	read(primary, 4, 1, 1)
	read(replica, 0, 0, 0)
	// A routed form can be old even when it is fetched after the commit.
	b := browser{handler: web.Routes(replica)}
	const path = "/products/1"
	form := b.request(t, "GET", path+"/edit", nil, http.StatusOK)
	fields := editFields(t, form.Body.String(), path)
	if fields.Get("version") != "0" {
		t.Fatal(fields.Get("version"))
	}
	fields.Set("product[name]", input.Name)
	fields.Set("product[inventory_count]", "9")
	b.handler = web.Routes(primary)
	conflict := b.request(t, "POST", path, fields, http.StatusConflict)
	if !strings.Contains(conflict.Body.String(), "Reload latest version") || !strings.Contains(conflict.Body.String(), `value="9"`) {
		t.Fatal(conflict.Body.String())
	}
	latest := b.request(t, "GET", path+"/edit", nil, http.StatusOK)
	if editFields(t, latest.Body.String(), path).Get("version") != "1" {
		t.Fatal("writer did not expose committed version")
	}
	read(primary, 4, 1, 1)
	_, err = reader.Exec(ctx, "SELECT pg_wal_replay_resume()")
	check(t, err)
	wait("pg_last_wal_replay_lsn() >= $1::pg_lsn", committed)
	read(replica, 4, 1, 1)
}
