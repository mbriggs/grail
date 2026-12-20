package job

import (
	"context"
	"encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/calendar"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

type person struct{ Name string }
type personRef = Reference[person, int64]

func TestReferenceSerialization(t *testing.T) {
	t.Parallel()
	type key struct {
		Tenant string
		ID     int64
	}
	type args struct {
		Nested []Reference[person, key]
		At     time.Time
	}
	id := key{"north", 9007199254740993}
	ref := Ref[person](id)
	ref.Record = &person{"never persist this"}
	at := time.Date(2026, 9, 1, 2, 3, 4, 500000001, time.UTC)
	raw, err := marshalPayload(args{[]Reference[person, key]{ref}, at})
	check(t, err)
	if string(raw) != `{"Nested":[{"Tenant":"north","ID":9007199254740993}],"At":"2026-09-01T02:03:04.500000001Z"}` {
		t.Fatal(string(raw))
	}
	var decoded args
	check(t, unmarshalPayload(raw, &decoded))
	got, ok := decoded.Nested[0].Key()
	if !ok || got != id || decoded.Nested[0].Record != nil || !decoded.At.Equal(at) {
		t.Fatal(decoded)
	}
	for _, value := range []any{personRef{}, Ref[person]((*int)(nil)), make(chan int)} {
		if _, err := marshalPayload(value); !errors.Is(err, ErrSerialization) {
			t.Fatal(err)
		}
	}
	zero := Ref[person](int64(0))
	if data, err := marshalPayload(zero); err != nil || string(data) != "0" {
		t.Fatal(string(data), err)
	}
	for _, raw := range []string{"null", `"42"`, `{"ID":42}`} {
		zero.Record = &person{}
		err := unmarshalPayload([]byte(raw), &zero)
		if !errors.Is(err, ErrInvalidPayload) || !errors.Is(err, ErrDeserialization) || zero.Record != nil {
			t.Fatal(raw, err)
		}
	}
	if _, err := Recurring("test", "@hourly", Queue[personRef]("people"), personRef{}, Options{}); !errors.Is(err, ErrSerialization) {
		t.Fatal(err)
	}
	if _, err := Callback(Queue[BatchNotification[personRef]]("done"), personRef{}, Options{}); !errors.Is(err, ErrSerialization) {
		t.Fatal(err)
	}
}

func TestLoadMany(t *testing.T) {
	t.Parallel()
	refs := []personRef{Ref[person](int64(2)), Ref[person](int64(1)), Ref[person](int64(2))}
	people := map[int64]*person{1: {"Ada"}, 2: {"Max"}}
	calls := 0
	find := func(ctx context.Context, db record.DB, ids []int64) (map[int64]*person, error) {
		calls++
		if !slices.Equal(ids, []int64{2, 1}) {
			t.Fatal(ids)
		}
		return people, nil
	}
	check(t, LoadMany(t.Context(), nil, refs, find))
	if calls != 1 || refs[0].Record != refs[2].Record || refs[0].Record.Name != "Max" || refs[1].Record.Name != "Ada" {
		t.Fatal(refs)
	}
	delete(people, 1)
	if err := LoadMany(t.Context(), nil, refs, find); !errors.Is(err, ErrRecordNotFound) {
		t.Fatal(err)
	}
	for _, r := range refs {
		if r.Record != nil {
			t.Fatal("partial load")
		}
	}
	refs[1] = personRef{}
	if err := LoadMany(t.Context(), nil, refs, find); !errors.Is(err, ErrInvalidPayload) || calls != 2 {
		t.Fatal(err, calls)
	}
}

func TestJobReferenceAttempts(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[personRef] = "people"
	_, err := db.Exec(ctx, `CREATE TABLE people(id bigint PRIMARY KEY,name text); INSERT INTO people VALUES(1,'old');CREATE TABLE attempts(id bigint)`)
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		r := Ref[person](int64(1))
		r.Record = &person{"secret"}
		return q.EnqueueAll(ctx, tx, []personRef{r})
	}))
	temporary := errors.New("database unavailable")
	var sequence []string
	runner := Runner[personRef]{Queue: q,
		Resolve: func(ctx context.Context, tx pgx.Tx, r *personRef) error {
			sequence = append(sequence, "resolve")
			_, execErr := tx.Exec(ctx, "INSERT INTO attempts VALUES(1)")
			if execErr != nil {
				return execErr
			}
			return r.Load(ctx, tx, func(ctx context.Context, db record.DB, id int64) (person, error) {
				if len(sequence) == 1 {
					return person{}, temporary
				}
				rows, queryErr := db.Query(ctx, "SELECT name FROM people WHERE id=$1", id)
				if queryErr != nil {
					return person{}, queryErr
				}
				return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[person])
			})
		},
		AroundPerform: func(ctx context.Context, tx pgx.Tx, r *personRef, next Next) error {
			sequence = append(sequence, "hook:"+r.Record.Name)
			return next(ctx)
		},
		Rules: []Rule[personRef]{{Discard: true, Match: func(err error) bool { return errors.Is(err, ErrRecordNotFound) }}},
	}
	handle := func(ctx context.Context, tx pgx.Tx, id int64, r personRef) error {
		sequence = append(sequence, "handle:"+r.Record.Name)
		return nil
	}
	worked, err := runner.WorkOneTx(ctx, db, handle)
	if !worked || !errors.Is(err, ErrDeserialization) || !errors.Is(err, temporary) || errors.Is(err, ErrInvalidPayload) {
		t.Fatal(worked, err)
	}
	var n int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM attempts").Scan(&n))
	if n != 0 {
		t.Fatal("lookup leaked a write")
	}
	var payload string
	check(t, db.QueryRow(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE failed_at IS NULL RETURNING payload::text").Scan(&payload))
	if payload != "1" {
		t.Fatal(payload)
	}
	_, err = db.Exec(ctx, "UPDATE people SET name='fresh'")
	check(t, err)
	worked, err = runner.WorkOneTx(ctx, db, handle)
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
	_, err = db.Exec(ctx, `DELETE FROM people; INSERT INTO grail_jobs.pending(queue,payload) VALUES('people','1')`)
	check(t, err)
	var stopped Stop
	runner.OnStop = func(_ context.Context, _ pgx.Tx, s Stop) error { stopped = s; return nil }
	worked, err = runner.WorkOneTx(ctx, db, handle)
	if !worked || err != nil || !stopped.Discarded || !errors.Is(stopped.Cause, ErrDeserialization) || !errors.Is(stopped.Cause, pgx.ErrNoRows) {
		t.Fatal(worked, err, stopped)
	}
	if !slices.Equal(sequence, []string{"resolve", "resolve", "hook:fresh", "handle:fresh", "resolve"}) {
		t.Fatal(sequence)
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM attempts").Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
}

func TestReferenceCopyErrors(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const q Queue[personRef] = "people"
	for _, submit := range []func(pgx.Tx) error{
		func(tx pgx.Tx) error { return q.EnqueueAll(ctx, tx, []personRef{Ref[person](int64(1)), {}}) },
		func(tx pgx.Tx) error {
			return q.EnqueueBatch(ctx, tx, []Entry[personRef]{{Value: Ref[person](int64(1))}, {}})
		},
	} {
		err := pgx.BeginFunc(ctx, db, submit)
		var cause *json.SemanticError
		var pg *pgconn.PgError
		if !errors.Is(err, ErrSerialization) || !errors.As(err, &cause) || !errors.As(err, &pg) {
			t.Fatal(err)
		}
	}
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return Queue[badArgument]("bad").EnqueueAll(ctx, tx, []badArgument{{}})
	})
	if !errors.Is(err, ErrSerialization) {
		t.Fatal(err)
	}
	var n int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}

type badArgument struct{}

func (badArgument) MarshalJSON() ([]byte, error) { panic("bad value") }
func (*badArgument) UnmarshalJSON([]byte) error  { panic("bad input") }

func TestReferenceInvalidDecoder(t *testing.T) {
	t.Parallel()
	var v badArgument
	err := unmarshalPayload([]byte("{}"), &v)
	if !errors.Is(err, ErrDeserialization) || !errors.Is(err, ErrInvalidPayload) {
		t.Fatal(err)
	}
}

func TestReferenceExternalBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	const queue Queue[[]personRef] = "external"
	_, err := db.Exec(ctx, "CREATE TABLE people(id bigint PRIMARY KEY,name text);INSERT INTO people VALUES(1,'Ada'),(2,'Max')")
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return queue.Enqueue(ctx, tx, []personRef{Ref[person](int64(2)), Ref[person](int64(1)), Ref[person](int64(2))})
	}))
	var calls int
	r := Runner[[]personRef]{Queue: queue, Resolve: func(ctx context.Context, tx pgx.Tx, refs *[]personRef) error {
		if tx != nil {
			t.Fatal("external lookup inside transaction")
		}
		return LoadMany(ctx, db, *refs, func(ctx context.Context, db record.DB, keys []int64) (map[int64]*person, error) {
			calls++
			rows, queryErr := db.Query(ctx, "SELECT id,name FROM people WHERE id=ANY($1)", keys)
			if queryErr != nil {
				return nil, queryErr
			}
			defer rows.Close()
			found := map[int64]*person{}
			for rows.Next() {
				var id int64
				var p person
				if scanErr := rows.Scan(&id, &p.Name); scanErr != nil {
					return nil, scanErr
				}
				found[id] = &p
			}
			return found, rows.Err()
		})
	}}
	poll, err := Select(db, nil, r.Handle(func(ctx context.Context, id int64, refs []personRef) error {
		if refs[0].Record.Name != "Max" || refs[1].Record.Name != "Ada" || refs[0].Record != refs[2].Record {
			t.Fatal(refs)
		}
		return nil
	}))
	check(t, err)
	worked, err := poll(ctx)
	if err != nil || !worked || calls != 1 {
		t.Fatal(err, worked, calls)
	}
}

// Decode directly so the worker's panic recovery cannot hide decoder bugs.
func FuzzArguments(f *testing.F) {
	for _, raw := range []string{
		"null", "9007199254740993", "{}",
		"\x00", "\\u0000", "\\\x00", "\\u0000\x00",
		`{"begin":null,"end":3,"exclude_end":true}`,
		`{"begin":1,"exclude_end":false}`,
		`{"value":"2025-11-02T01:30:00-04:00","time_zone":"America/New_York"}`,
		`{"value":"0000-01-01T00:00:00Z","time_zone":"UTC"}`,
		`{"value":"9999-12-31T23:59:59Z","time_zone":"UTC"}`,
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 8192 {
			return
		}
		_, err := marshalPayload(raw)
		if errors.Is(err, ErrSerialization) != (!utf8.ValidString(raw) || strings.ContainsRune(raw, 0)) {
			t.Fatalf("JSONB string %q: %v", raw, err)
		}
		var ref personRef
		var key *int64
		valid := json.Unmarshal([]byte(raw), &key) == nil && key != nil
		if ok := json.Unmarshal([]byte(raw), &ref) == nil; ok != valid || ok && (ref.Record != nil || ref.key != *key || !ref.set) {
			t.Fatal("reference changed key or accepted missing key")
		}
		var span Range[int64]
		if json.Unmarshal([]byte(raw), &span) == nil {
			wire, err := json.Marshal(span)
			var again Range[int64]
			if err != nil || json.Unmarshal(wire, &again) != nil || !reflect.DeepEqual(span, again) {
				t.Fatalf("range round trip: %s, %v", wire, err)
			}
		}
		var at calendar.ZonedTime
		if json.Unmarshal([]byte(raw), &at) == nil {
			wire, err := json.Marshal(at)
			var again calendar.ZonedTime
			if err != nil || json.Unmarshal(wire, &again) != nil || !again.Equal(at.Time) || again.Location().String() != at.Location().String() {
				t.Fatalf("zoned time round trip: %s, %v", wire, err)
			}
		}
	})
}

func TestZonedTimeUTCOverflow(t *testing.T) {
	for _, stamp := range []string{"0000-01-01T00:00:00+00:01", "9999-12-31T23:59:59-00:01"} {
		at := calendar.ZonedTime{Time: time.Unix(123, 0).UTC()}
		before := at
		err := unmarshalPayload([]byte(`{"value":"`+stamp+`","time_zone":"UTC"}`), &at)
		if !errors.Is(err, ErrInvalidPayload) || at != before {
			t.Fatal(stamp, at, err)
		}
	}
}

func TestJobJSONBNUL(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const queue Queue[string] = "names"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := queue.Enqueue(ctx, tx, "a\x00b"); !errors.Is(err, ErrSerialization) {
			t.Errorf("NUL argument: %v", err)
		}
		// Refusing the argument must leave the caller's transaction usable.
		return queue.Enqueue(ctx, tx, "a\\u0000b")
	}))
	worked, err := queue.WorkOneTx(ctx, db, func(_ context.Context, _ pgx.Tx, _ int64, name string) error {
		if name != "a\\u0000b" {
			t.Errorf("literal escape changed to %q", name)
		}
		return nil
	})
	if !worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestCursorJSONBNUL(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	const queue Queue[int] = "pages"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return queue.Enqueue(ctx, tx, 1) }))
	runner := Runner[int]{Queue: queue, Resume: &ResumePolicy[int]{}}
	worked, err := runner.WorkOneTx(ctx, db, func(ctx context.Context, tx pgx.Tx, _ int64, _ int) error {
		return RunCursor(ctx, Step{Name: "copy"}, "", func(c *Cursor[string]) error {
			if err := queue.Enqueue(ctx, tx, 2); err != nil {
				return err
			}
			return c.Pause("bad\x00key")
		})
	})
	if !worked || !errors.Is(err, ErrSerialization) {
		t.Errorf("worked %t, cursor error %v", worked, err)
	}
	var retried bool
	check(t, db.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(
 payload='1' AND attempts=1 AND continuation='{}' AND claim_token IS NULL
 AND failed_at IS NULL AND last_error IS NOT NULL) FROM grail_jobs.pending`).Scan(&retried))
	if !retried {
		t.Fatal("expected only the original page, rolled back and scheduled for retry")
	}
}

func TestReferenceMixedFailure(t *testing.T) {
	cleanup := errors.New("cleanup failed")
	failure := errors.Join(pgx.ErrNoRows, cleanup)
	r := Ref[person](1)
	r.Record = &person{"stale"}
	err := r.Resolve(func(int) (person, error) { return person{}, failure })
	if r.Record != nil || errors.Is(err, ErrRecordNotFound) || !errors.Is(err, cleanup) {
		t.Fatalf("single lookup classified a mixed failure as missing: %v", err)
	}
	refs := []Reference[person, int]{r}
	err = ResolveMany(refs, func([]int) (map[int]*person, error) { return nil, failure })
	if errors.Is(err, ErrRecordNotFound) || !errors.Is(err, cleanup) {
		t.Fatalf("batch lookup classified a mixed failure as missing: %v", err)
	}
}
