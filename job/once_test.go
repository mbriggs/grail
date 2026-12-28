package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

// bothEngines runs a test on PostgreSQL and SQLite.
func bothEngines(t *testing.T, run func(*testing.T, record.DB)) {
	t.Helper()
	t.Run("postgres", func(t *testing.T) { t.Parallel(); run(t, pg.Wrap(pgtest.Postgres(t, Migrations()))) })
	t.Run("sqlite", func(t *testing.T) { t.Parallel(); run(t, sqlite.Wrap(migratedQueue(t))) })
}

var errPanic = errors.New("panic")

func TestOnce(t *testing.T) {
	t.Parallel()
	refused := errors.New("refused")
	for _, tt := range []struct {
		name   string
		first  error
		second error // From Once, on the next run.
		calls  int   // After two runs.
	}{
		{"finished", nil, nil, 1},
		{"certainly nothing", NotApplied(refused), nil, 2},
		{"lost connection", io.ErrUnexpectedEOF, ErrOutcomeUnknown, 1},
		{"timeout", context.DeadlineExceeded, ErrOutcomeUnknown, 1},
		{"panic", errPanic, ErrOutcomeUnknown, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			bothEngines(t, func(t *testing.T, db record.DB) {
				calls := 0
				call := func(context.Context) error {
					if calls++; calls == 1 {
						if errors.Is(tt.first, errPanic) {
							panic("after the call")
						}
						return tt.first
					}
					return nil
				}
				if err := Once(t.Context(), db, "mail:1", call); !errors.Is(tt.first, errPanic) && !errors.Is(err, tt.first) || errors.Is(err, ErrOutcomeUnknown) != (tt.second != nil) {
					t.Fatalf("first run: %v", err)
				}
				if err := Once(t.Context(), db, "mail:1", call); !errors.Is(err, tt.second) || calls != tt.calls {
					t.Fatalf("second run: %v after %d calls", err, calls)
				}
				check(t, Once(t.Context(), db, "mail:2", func(context.Context) error { return nil }))
			})
		})
	}
}

// Workers with the same key at the same time make one call between them.
func TestOnceTogether(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		var calls atomic.Int32
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				err := Once(t.Context(), db, "mail", func(context.Context) error {
					calls.Add(1)
					time.Sleep(20 * time.Millisecond)
					return nil
				})
				if err != nil && !errors.Is(err, ErrOutcomeUnknown) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if calls.Load() != 1 {
			t.Fatalf("%d calls", calls.Load())
		}
	})
}

func TestOnceRefusals(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		never := func(context.Context) error { t.Error("called"); return nil }
		check(t, db.Transaction(t.Context(), func(tx record.Tx) error {
			if Once(t.Context(), tx, "mail", never) == nil {
				t.Error("accepted a transaction")
			}
			return nil
		}))
		if Once(t.Context(), db, "", never) == nil || Once(t.Context(), db, "mail", nil) == nil || Once(t.Context(), nil, "mail", never) == nil {
			t.Error("accepted a missing argument")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := Once(ctx, db, "mail", never); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		var marks int
		table := "grail_jobs.effects"
		if isSQLite(db) {
			table = "grail_jobs_effects"
		}
		check(t, record.ScanRow(t.Context(), db, "SELECT count(*) FROM "+table, nil, &marks))
		if marks != 0 {
			t.Errorf("%d marks left", marks)
		}
	})
}

// A job whose call may have worked fails at once, although a rule matches every error. A
// manual retry doesn't repeat the call, and continues after the steps that were done.
func TestUnknownOutcomeParks(t *testing.T) {
	t.Parallel()
	for _, optOut := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume on error %v", !optOut), func(t *testing.T) {
			t.Parallel()
			bothEngines(t, func(t *testing.T, db record.DB) { unknownOutcomeParks(t, db, optOut) })
		})
	}
}

func unknownOutcomeParks(t *testing.T, db record.DB, optOut bool) {
	t.Helper()
	const q Queue[int] = "mail"
	ctx := t.Context()
	enqueueOne(t, db, q, 1)
	render := Step{Name: "render"}
	var steps, calls, stops int
	r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{DisableResumeOnError: optOut}, Rules: []Rule[int]{{Name: "any", Match: func(error) bool { return true }, Attempts: 9, Wait: Fixed(0, 0)}},
		OnStop: func(ctx context.Context, _ record.Tx, _ *int, s Stop) error {
			stops++
			if !errors.Is(s.Cause, ErrOutcomeUnknown) || Once(ctx, db, "other", func(context.Context) error { return nil }) == nil {
				t.Error("in a callback:", s.Cause)
			}
			return nil
		}}
	h := r.Handle(func(ctx context.Context, _ int64, _ int) error {
		if err := render.Run(ctx, func() error { steps++; return nil }); err != nil {
			return err
		}
		return Once(ctx, db, "mail:1", func(context.Context) error { calls++; return io.ErrUnexpectedEOF })
	})
	for range 2 {
		worked, err := pollHandler(t, ctx, db, h)
		if !worked || !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatal(worked, err)
		}
		failures, err := q.Failures(ctx, db, 0, 10)
		check(t, err)
		if len(failures) != 1 {
			t.Fatalf("%d failures", len(failures))
		}
		_, err = q.Retry(ctx, db, failures[0].ID)
		check(t, err)
	}
	if steps != 1 || calls != 1 || stops != 2 {
		t.Fatalf("%d steps, %d calls, %d stops", steps, calls, stops)
	}
}

func TestOnceInTransactionalJob(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		const q Queue[int] = "mail"
		enqueueOne(t, db, q, 1)
		once := func(ctx context.Context) error {
			return Once(ctx, db, "mail:1", func(context.Context) error { t.Error("called"); return nil })
		}
		hooks := 0
		r := Runner[int]{Queue: q, AroundPerform: func(ctx context.Context, _ record.Tx, _ *int, next Next) error {
			if hooks++; once(ctx) == nil {
				t.Error("accepted in a hook")
			}
			return next(ctx)
		}}
		_, err := pollHandler(t, t.Context(), db, r.HandleTx(func(ctx context.Context, _ record.Tx, _ int64, _ int) error { return once(ctx) }))
		if err == nil || errors.Is(err, ErrOutcomeUnknown) || hooks != 1 {
			t.Fatal(err, hooks)
		}
	})
}

// Before the call, the database writes the mark but its reply is lost, and another try finds
// the mark of its own attempt. After the call, the finished mark needs another try.
func TestOnceWithLostReplies(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"before the call", "after the call"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			db, pool, _, proxy := silentQueue(t, 5)
			check(t, record.ScanRow(t.Context(), pool, "SELECT 1", nil, new(int)))
			lose := func() {
				proxy.Mute()
				time.AfterFunc(6*time.Second, proxy.Heal)
			}
			if at == "before the call" {
				// A new statement is prepared first, and then only that reply would be lost.
				check(t, Once(t.Context(), pool, "earlier mail", func(context.Context) error { return nil }))
				lose()
			}
			calls := 0
			check(t, Once(t.Context(), pool, "mail", func(context.Context) error {
				if calls++; at == "after the call" {
					lose()
				}
				return nil
			}))
			check(t, Once(t.Context(), db, "mail", func(context.Context) error { calls++; return nil }))
			if calls != 1 {
				t.Fatalf("%d calls", calls)
			}
		})
	}
}

// The call worked, but nothing can say so in the database. The job is done, and somebody has
// to hear about the mark: another run with this key can't know either.
func TestOnceWithUnsavedSuccess(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		refuse := []string{`CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'read only'; END $$`,
			"CREATE TRIGGER refuse BEFORE UPDATE ON grail_jobs.effects FOR EACH ROW EXECUTE FUNCTION refuse()"}
		if isSQLite(db) {
			refuse = []string{"CREATE TRIGGER refuse BEFORE UPDATE ON grail_jobs_effects BEGIN SELECT RAISE(ABORT,'read only'); END"}
		}
		for _, query := range refuse {
			_, err := db.Exec(t.Context(), query)
			check(t, err)
		}
		var reported []error
		ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { reported = append(reported, e.Err) })
		calls := 0
		call := func(context.Context) error { calls++; return nil }
		check(t, Once(ctx, db, "mail:1", call))
		if len(reported) != 1 || !strings.Contains(reported[0].Error(), `"mail:1" took effect`) || !strings.Contains(reported[0].Error(), "read only") || errors.Unwrap(reported[0]) == nil {
			t.Fatal(reported)
		}
		if err := Once(ctx, db, "mail:1", call); !errors.Is(err, ErrOutcomeUnknown) || calls != 1 {
			t.Fatal(err, calls)
		}
	})
}
