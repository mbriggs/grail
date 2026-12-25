package pgtest_test

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/testdb/pg"
)

// stopped reports how a helper ended a test, without ending this one.
type stopped struct {
	testing.TB
	why string
}

func (s *stopped) Fatalf(format string, args ...any) { s.Fatal(fmt.Sprintf(format, args...)) }

func (s *stopped) Fatal(args ...any) {
	s.why = fmt.Sprint(args...)
	panic(s)
}

func why(t *testing.T, run func(testing.TB)) (reason string) {
	t.Helper()
	fake := &stopped{TB: t}
	defer func() {
		if caught := recover(); caught != nil && caught != any(fake) {
			panic(caught)
		}
		reason = fake.why
	}()
	run(fake)
	return ""
}

func TestRace(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	pool := pgtest.Fresh(t, raw, migrations)
	if n := pool.Config().MaxConns; n != 4 {
		t.Error("a test can open", n, "connections")
	}
	db := pg.Wrap(pool)
	testdb.Run(t, db, "ALTER TABLE items ADD stock int NOT NULL DEFAULT 1; INSERT INTO items(id) VALUES (1), (2)")
	stock := func(id int) int { return testdb.Read[int](t, db, "SELECT stock FROM items WHERE id=$1", id) }
	hold := func(tx record.Tx) error {
		_, err := tx.Exec(t.Context(), "UPDATE items SET stock=0 WHERE id=1")
		return err
	}
	sell := func(id int) func() error {
		return func() error {
			n, err := db.Exec(t.Context(), "UPDATE items SET stock=stock-1 WHERE id=$1 AND stock>0", id)
			if err == nil && n == 0 {
				err = errSoldOut
			}
			return err
		}
	}
	during := 0
	err := pgtest.Race(t, db, hold, sell(1), func(record.Tx) error {
		during = stock(1)
		return nil
	})
	if !errors.Is(err, errSoldOut) || during != 1 || stock(1) != 0 {
		t.Fatal("the sale didn't wait", err, during, stock(1))
	}
	testdb.Run(t, db, "UPDATE items SET stock=1")
	// Another row's change has nothing to wait for, so the test proves nothing.
	if got := why(t, func(tb testing.TB) { _ = pgtest.Race(tb, db, hold, sell(2)) }); !strings.Contains(got, "without waiting") {
		t.Error("accepted a change that never waited", got)
	}
	refused := errors.New("refused")
	if got := why(t, func(tb testing.TB) {
		_ = pgtest.Race(tb, db, func(record.Tx) error { return refused }, sell(1))
	}); !strings.Contains(got, "refused") {
		t.Error(got)
	}
	if got := why(t, func(tb testing.TB) {
		_ = pgtest.Race(tb, db, hold, sell(1), func(record.Tx) error { return refused })
	}); !strings.Contains(got, "refused") {
		t.Error(got)
	}
}

// A check that ends the change's own goroutine must not hang the race.
func TestRaceEndsEarly(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	db := pg.Wrap(pgtest.Fresh(t, raw, migrations))
	hold := func(record.Tx) error { return nil }
	leave := func() error { runtime.Goexit(); return nil }
	if got := why(t, func(tb testing.TB) { _ = pgtest.Race(tb, db, hold, leave) }); !strings.Contains(got, "without waiting") {
		t.Error(got)
	}
}

var errSoldOut = errors.New("sold out")

func TestPoolSetting(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	join := "?"
	if strings.Contains(raw, "?") {
		join = "&"
	}
	raw += join + "pool_max_conns=7"
	if n := pgtest.Fresh(t, raw, migrations).Config().MaxConns; n != 7 {
		t.Error("ignored the URL", n)
	}
	if err := pgtest.Tx(t, raw).QueryRow(t.Context(), "SELECT 1").Scan(new(int)); err != nil {
		t.Error(err)
	}
}
