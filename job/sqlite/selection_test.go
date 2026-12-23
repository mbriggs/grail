package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestIdleClaimsLeaveWriterFree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	reader, calls := testdb.SQLiteQueries(t, db)
	_, err := reader.ExecContext(t.Context(), "PRAGMA busy_timeout=0")
	mustOK(t, err)
	const labels Queue[int] = "labels"
	const mail Queue[int] = "mail"
	mustOK(t, Queue[int]("unrelated").Submit(ctx, records, 1))
	mustOK(t, mail.Submit(ctx, records, 2))
	mustOK(t, mail.Pause(ctx, records))
	var delivered []int
	handle := func(_ context.Context, _ int64, value int) error {
		delivered = append(delivered, value)
		return nil
	}
	selected, err := Select(sqlite.Wrap(reader), nil, Runner[int]{Queue: mail}.Handle(handle), Runner[int]{Queue: labels}.Handle(handle))
	mustOK(t, err)
	single := labels.Handle(handle).mustPoll(t, reader)

	// These jobs belong to the writer until it commits. Unrelated and
	// paused jobs must not send either poller into a write transaction.
	mustOK(t, sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := labels.Enqueue(ctx, tx, 3); err != nil {
			return err
		}
		if err := labels.Enqueue(ctx, tx, 4); err != nil {
			return err
		}
		for name, poll := range map[string]job.Poll{"single": single, "selected": selected} {
			calls()
			worked, err := poll(ctx)
			if n := calls(); worked || err != nil || n != 1 {
				t.Errorf("%s idle poll: worked=%v calls=%d err=%v", name, worked, n, err)
			}
		}
		return nil
	}))
	for _, poll := range []job.Poll{selected, single} {
		if worked, err := poll(ctx); !worked || err != nil {
			t.Fatal(worked, err)
		}
	}
	if len(delivered) != 2 || delivered[0] != 3 || delivered[1] != 4 {
		t.Fatal(delivered)
	}
}

func TestSelectedClaims(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const a Queue[int] = "print_1"
	const b Queue[string] = "print_2"
	const c Queue[string] = "printX2"
	const unknown Queue[string] = "unknown"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(unknown.SubmitWith(ctx, records, "leave", job.Options{Priority: -200}))
	check(c.SubmitWith(ctx, records, "wildcard", job.Options{Priority: -100}))
	check(c.Pause(ctx, records))
	check(b.Submit(ctx, records, "tie"))
	check(a.Submit(ctx, records, 1))
	check(b.SubmitWith(ctx, records, "urgent", job.Options{Priority: -10}))
	check(a.SubmitWith(ctx, records, 2, job.Options{Priority: 5}))
	check(b.SubmitWith(ctx, records, "later", job.Options{Priority: -150, At: time.Now().Add(time.Hour)}))
	_, err := db.ExecContext(ctx, "CREATE TABLE printed(value INTEGER)")
	check(err)
	var got any
	offline := errors.New("offline")
	handlers := []Handler{
		Runner[string]{Queue: b}.Handle(func(work context.Context, _ int64, v string) error { got = v; return db.PingContext(work) }),
		Runner[int]{Queue: a, Attempts: 1}.HandleTx(func(work context.Context, tx record.Tx, _ int64, v int) error {
			got = v
			if _, execErr := tx.Exec(work, "INSERT INTO printed VALUES(?)", v); execErr != nil {
				return execErr
			}
			if v == 2 {
				return offline
			}
			return nil
		}),
		Runner[string]{Queue: c}.Handle(func(_ context.Context, _ int64, v string) error { got = v; return nil }),
	}
	build := func(patterns ...string) job.Poll {
		t.Helper()
		poll, selectErr := Select(records, patterns, handlers...)
		check(selectErr)
		return poll
	}
	all, ordered, prefix := build("*"), build("print_1", "print_*"), build("print_*")
	run := func(poll job.Poll, want any, failure error) {
		t.Helper()
		got = nil
		worked, pollErr := poll(ctx)
		if worked != (want != nil) || got != want || !errors.Is(pollErr, failure) {
			t.Fatalf("got %v, %v, %v want %v, %v", worked, got, pollErr, want, failure)
		}
	}
	run(all, "urgent", nil)
	run(all, "tie", nil)
	check(b.SubmitWith(ctx, records, "last", job.Options{Priority: -10}))
	check(c.Resume(ctx, sqlite.Wrap(other)))
	run(ordered, 1, nil)
	run(prefix, 2, offline)
	run(prefix, "last", nil)
	run(prefix, nil, nil)
	run(all, "wildcard", nil)
	run(all, nil, nil)
	var printed int
	check(other.QueryRowContext(ctx, "SELECT count(*) FROM printed").Scan(&printed))
	failed, err := a.Failures(ctx, sqlite.Wrap(other), 0, 2)
	check(err)
	if printed != 1 || len(failed) != 1 || failed[0].Attempts != 1 {
		t.Fatal(printed, failed)
	}
	s, err := unknown.Stats(ctx, sqlite.Wrap(other))
	check(err)
	if s.Ready != 1 {
		t.Fatal(s)
	}
}

func TestInvalidSelection(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	fn := func(context.Context, int64, int) error { return nil }
	h := Runner[int]{Queue: "a"}.Handle(fn)
	for _, bad := range []Handler{{}, h, Runner[int]{Queue: "b"}.Handle(nil), Runner[int]{Queue: "c", Attempts: -1}.Handle(fn), Runner[int]{Queue: "a*"}.Handle(fn)} {
		if _, err := Select(records, nil, h, bad); err == nil {
			t.Fatal("accepted invalid handler")
		}
	}
	for _, p := range []string{"", "missing", "a**", "a*b"} {
		if _, err := Select(records, []string{p}, h); err == nil {
			t.Fatal(p)
		}
	}
	if _, err := Select(nil, nil, h); err == nil {
		t.Fatal("nil database")
	}
	if _, err := Select(records, nil); err == nil {
		t.Fatal("empty registry")
	}
}

func TestQueueRegistration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)

	t.Run("producer", func(t *testing.T) {
		const notices Queue[job.BatchResult] = "notices"
		missing := notices.WithEnqueueHook(nil)
		if submitErr := missing.Submit(ctx, records, job.BatchResult{}); submitErr == nil {
			t.Fatal("explicit nil hook submitted a job")
		}
		if scheduleErr := (Scheduler{Producers: []ScheduledProducer{missing.Scheduled()}}).Check(); scheduleErr == nil {
			t.Fatal("explicit nil hook accepted for a recurring job")
		}
		if poll, pollErr := BatchCallbacks(records, ForCallbacks(missing)); poll != nil || pollErr == nil {
			t.Fatal("explicit nil hook accepted for a batch callback", pollErr)
		}

		// A producer with only a queue deliberately passes the payload through.
		producer := Producer[job.BatchResult]{Queue: notices}
		mustOK(t, (Scheduler{Producers: []ScheduledProducer{producer.Scheduled()}}).Check())
		id, startErr := StartBatch(ctx, records, BatchOptions{OnFinish: BatchCallback{Queue: notices, RequireProducer: true}}, nil)
		mustOK(t, startErr)
		if poll, dbErr := BatchCallbacks(nil, ForCallbacks(producer)); poll != nil || dbErr == nil {
			t.Fatal("missing database", dbErr)
		}
		callbacks, callbackErr := BatchCallbacks(records, ForCallbacks(producer))
		mustOK(t, callbackErr)
		if worked, pollErr := callbacks(ctx); !worked || pollErr != nil {
			t.Fatal("callback missing", worked, pollErr)
		}
		var result job.BatchResult
		deliver, registrationErr := notices.Handle(func(_ context.Context, _ int64, value job.BatchResult) error {
			result = value
			return nil
		}).Poll(records)
		mustOK(t, registrationErr)
		if worked, pollErr := deliver(ctx); !worked || pollErr != nil || result.ID != id {
			t.Fatal("callback lost its original batch", worked, pollErr, result)
		}
	})
	const inventory Queue[int] = "inventory"
	const notify Queue[string] = "notify"
	var sent string
	send := func(_ context.Context, _ int64, name string) error { sent = name; return nil }
	for _, h := range []Handler{
		{}, notify.Handle(nil), inventory.HandleTx(nil), Queue[string]("").Handle(send), Queue[string]("bad*").Handle(send),
		Runner[string]{Queue: notify, Rules: []Rule[string]{{}}}.Handle(send),
		Runner[string]{Queue: notify, Rules: []Rule[string]{{Name: "offline", Match: func(error) bool { return true }, Queue: "retry*"}}}.Handle(send),
		Runner[string]{Queue: notify, Resume: &ResumePolicy[string]{Queue: " invalid"}}.Handle(send),
		Runner[string]{Queue: notify, Resume: &ResumePolicy[string]{MaxResumptions: -1}}.Handle(send),
		Runner[string]{Queue: notify, Attempts: -1}.Handle(send),
	} {
		if poll, err := h.Poll(records); err == nil || poll != nil {
			t.Fatal("invalid registration", err)
		}
	}
	if poll, err := notify.Handle(send).Poll(nil); err == nil || poll != nil {
		t.Fatal("missing database", err)
	}
	notifyPoll, err := notify.Handle(send).Poll(records)
	mustOK(t, err)
	reserve, err := inventory.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, n int) error {
		if n != 5 {
			return errors.New("unexpected amount")
		}
		return notify.Enqueue(ctx, tx, "reserved")
	}).Poll(records)
	mustOK(t, err)
	abort := errors.New("cancel")
	err = sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		// Enqueue must require a transaction even though Submit accepts a pool.
		var enqueue func(context.Context, record.Tx, int) error = inventory.Enqueue
		if enqueueErr := enqueue(ctx, tx, 8); enqueueErr != nil {
			return enqueueErr
		}
		if submitErr := inventory.Submit(ctx, tx, 9); submitErr != nil {
			return submitErr
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if worked, err := reserve(ctx); worked || err != nil {
		t.Fatal("job escaped rollback", worked, err)
	}
	mustOK(t, inventory.SubmitWith(ctx, records, 8, job.Options{At: time.Now().Add(time.Hour)}))
	if worked, err := reserve(ctx); worked || err != nil {
		t.Fatal("scheduled job ran early", worked, err)
	}
	mustOK(t, inventory.Submit(ctx, records, 7))
	mustOK(t, inventory.SubmitWith(ctx, records, 5, job.Options{Priority: -1}))
	for _, poll := range []job.Poll{reserve, notifyPoll} {
		if worked, err := poll(ctx); !worked || err != nil {
			t.Fatal("missing work", worked, err)
		}
	}
	if sent != "reserved" {
		t.Fatal(sent)
	}
}

func (h Handler) mustPoll(t testing.TB, db *sql.DB) job.Poll {
	t.Helper()
	poll, err := h.Poll(sqlite.Wrap(db))
	mustOK(t, err)
	return poll
}

func (h Handler) checkInvalid(t testing.TB, db *sql.DB) {
	t.Helper()
	if poll, err := h.Poll(sqlite.Wrap(db)); err == nil || poll != nil {
		t.Fatalf("invalid poller accepted, error %v", err)
	}
}
