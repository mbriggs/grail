package pg_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

type meeting struct {
	ID      int64       `db:"id"`
	Local   time.Time   `db:"local"`
	Instant time.Time   `db:"instant"`
	Day     time.Time   `db:"day"`
	List    []time.Time `db:"list"`
}

// Each write must store one instant, whatever zone the time came in and however pgx
// sends it.
func TestTimestampZone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := testdb.Postgres(t)
	if _, err := pool.Exec(ctx, "CREATE TABLE meetings (id bigint PRIMARY KEY, local timestamp, instant timestamptz, day date, list timestamp[])"); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]pgx.QueryExecMode{"prepared": pgx.QueryExecModeCacheStatement, "described": pgx.QueryExecModeCacheDescribe, "exec": pgx.QueryExecModeExec, "simple": pgx.QueryExecModeSimpleProtocol} {
		config := pool.Config()
		config.ConnConfig.DefaultQueryExecMode = mode
		config.MaxConns = 1
		config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
			many, err := conn.LoadType(ctx, "tsmultirange[]")
			if err == nil {
				conn.TypeMap().RegisterType(many)
			}
			return err
		}
		db, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(name, func(t *testing.T) { checkZones(ctx, t, pgdb.Wrap(db), mode) })
		db.Close()
	}
}

func checkZones(ctx context.Context, t *testing.T, db record.DB, mode pgx.QueryExecMode) {
	t.Helper()
	at := time.Date(2026, 12, 25, 21, 30, 0, 123000, time.FixedZone("EST", -5*60*60))
	id, local := arel.Column[*meeting, int64]("id"), arel.Column[*meeting, time.Time]("local")
	instant, day := arel.Column[*meeting, time.Time]("instant"), arel.Column[*meeting, time.Time]("day")
	list := arel.Column[*meeting, []time.Time]("list")
	s := pgStore[meeting]("", "meetings", []string{"id"}, []string{"id", "local", "instant", "day", "list"}, nil)
	row := func(n int64) record.Row[meeting] {
		return record.Row[meeting]{id.Set(n), local.Set(at), instant.Set(at), day.Set(at), list.Set([]time.Time{at})}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("TRUNCATE meetings")
	if _, err := s.Create(ctx, db, row(1)...); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertAll(ctx, db, []record.Row[meeting]{row(2), row(3)}, record.InsertOptions[meeting]{}); err != nil {
		t.Fatal(err)
	}
	args := []any{int64(4), at, &at, at, []time.Time{at}}
	const insert = "INSERT INTO meetings VALUES ($1, $2, $3, $4, $5)"
	exec(insert, args...)
	if args[1] != any(at) {
		t.Error("changed the caller's arguments")
	}
	rows := int64(4)
	if mode != pgx.QueryExecModeSimpleProtocol && mode != pgx.QueryExecModeExec {
		copyMeetings(ctx, t, db, insert, func(n int64) []any { return []any{n, at, at, at, []time.Time{at}} })
		rows = 6
	}
	count := func(where ...arel.Predicate[*meeting]) int64 {
		t.Helper()
		query, args, err := s.Table().Where(where...).Build()
		if err != nil {
			t.Fatal(err)
		}
		cursor, err := db.Query(ctx, query, args...)
		if err != nil {
			t.Fatal(err)
		}
		found := int64(0)
		for cursor.Next() {
			found++
		}
		if err := cursor.Close(); err != nil {
			t.Fatal(err)
		}
		return found
	}
	for name, where := range map[string]arel.Predicate[*meeting]{
		"local": local.Eq(at), "UTC": local.Eq(at.UTC()), "in": local.In(at), "between": local.Expr().Between(at, at),
		"instant": instant.Eq(at),
	} {
		if got := count(where); got != rows {
			t.Errorf("%s matched %d of %d rows", name, got, rows)
		}
	}
	var found meeting
	cursor, err := db.Query(ctx, "SELECT local, instant, list FROM meetings WHERE local = $1 ORDER BY id DESC", at)
	if err != nil {
		t.Fatal(err)
	}
	for cursor.Next() {
		if err := cursor.Scan(&found.Local, &found.Instant, &found.List); err != nil {
			t.Fatal(err)
		}
		if !found.Local.Equal(at) || !found.Instant.Equal(at) || len(found.List) != 1 || !found.List[0].Equal(at) {
			t.Error("stored another moment", found)
		}
	}
	if err := cursor.Close(); err != nil {
		t.Fatal(err)
	}
	// Only a described statement knows that the column is a date.
	if rows == 6 {
		if got := count(day.Eq(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))); got != rows {
			t.Errorf("a date moved to another day in %d rows", rows-got)
		}
	}
	stamp := pgtype.Timestamp{Time: at, Valid: true}
	span := pgtype.Range[pgtype.Timestamp]{Lower: stamp, LowerType: pgtype.Inclusive, Upper: stamp, UpperType: pgtype.Inclusive, Valid: true}
	if mode != pgx.QueryExecModeSimpleProtocol && mode != pgx.QueryExecModeExec {
		checkPgtypes(ctx, t, db, at, stamp, span)
	}
	checkWrappers(ctx, t, db, at)
	exec("INSERT INTO meetings VALUES (9, $1, now(), now(), $2)", (*time.Time)(nil), []time.Time(nil))
	if got := count(local.IsNull(), list.IsNull()); got != 1 {
		t.Error("lost a NULL", got)
	}
}

func checkPgtypes(ctx context.Context, t *testing.T, db record.DB, at time.Time, stamp pgtype.Timestamp, span pgtype.Range[pgtype.Timestamp]) {
	t.Helper()
	many := pgtype.Multirange[pgtype.Range[pgtype.Timestamp]]{span}
	cursor, err := db.Query(ctx, `SELECT lower($1::tsrange), lower(($2::tsrange[])[1]), lower($3::tsmultirange), lower(($4::tsmultirange[])[1]), $5::timestamp, ($6::timestamp[])[1]`,
		span, []pgtype.Range[pgtype.Timestamp]{span}, many, []pgtype.Multirange[pgtype.Range[pgtype.Timestamp]]{many}, stamp, []pgtype.Timestamp{stamp})
	if err != nil {
		t.Fatal(err)
	}
	var got [6]time.Time
	for cursor.Next() {
		if err := cursor.Scan(&got[0], &got[1], &got[2], &got[3], &got[4], &got[5]); err != nil {
			t.Fatal(err)
		}
	}
	if err := cursor.Close(); err != nil {
		t.Fatal(err)
	}
	for i, found := range got {
		if !found.Equal(at) {
			t.Error(i, "stored another moment", found)
		}
	}
	if span.Lower.Time.Location() == time.UTC {
		t.Error("changed the caller's range")
	}
}

func copyMeetings(ctx context.Context, t *testing.T, db record.DB, insert string, row func(int64) []any) {
	t.Helper()
	err := db.Transaction(ctx, func(tx record.Tx) error {
		bulk := tx.(interface {
			CopyFrom(context.Context, []string, []string, int, func(int) ([]any, error)) error
			ExecBatch(context.Context, string, [][]any) ([]int64, error)
		})
		if err := bulk.CopyFrom(ctx, []string{"meetings"}, []string{"id", "local", "instant", "day", "list"}, 1, func(int) ([]any, error) { return row(5), nil }); err != nil {
			return err
		}
		_, err := bulk.ExecBatch(ctx, insert, [][]any{row(6)})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Every other way that a query can be given a time.
func checkWrappers(ctx context.Context, t *testing.T, db record.DB, at time.Time) {
	t.Helper()
	stamp, list := pgtype.Timestamp{Time: at, Valid: true}, []time.Time{at}
	want := at.UTC().Format("2006-01-02 15:04:05.999999")
	check := func(name string, rows record.Rows, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(name, err)
		}
		var got string
		for rows.Next() {
			if err := rows.Scan(&got); err != nil {
				t.Fatal(name, err)
			}
		}
		if err := rows.Close(); err != nil {
			t.Fatal(name, err)
		}
		if got != want {
			t.Errorf("%s stored %s, want %s", name, got, want)
		}
	}
	for name, arg := range map[string]any{
		"NullTime": sql.NullTime{Time: at, Valid: true}, "Null": sql.Null[time.Time]{V: at, Valid: true}, "pointer": &stamp,
		"named": pgx.NamedArgs{"at": at}, "strict": pgx.StrictNamedArgs{"at": at},
	} {
		query := "SELECT ($1::timestamp)::text"
		if name == "named" || name == "strict" {
			query = "SELECT (@at::timestamp)::text"
		}
		rows, err := db.Query(ctx, query, arg)
		check(name, rows, err)
	}
	for name, arg := range map[string]any{"list": &list, "nullable items": []*time.Time{&at, nil}} {
		rows, err := db.Query(ctx, "SELECT (($1::timestamp[])[1])::text", arg)
		check(name, rows, err)
	}
	err := db.Transaction(ctx, func(tx record.Tx) error {
		native, err := pgdb.Unwrap(tx)
		if err != nil {
			return err
		}
		var got string
		if err = native.QueryRow(ctx, "SELECT ($1::timestamp)::text", at).Scan(&got); err != nil || got != want {
			t.Error("native transaction", got, err)
		}
		rows, err := native.Query(ctx, "SELECT ($1::timestamp)::text", at)
		if err != nil {
			return err
		}
		if got, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[string]); err != nil || got != want {
			t.Error("native query", got, err)
		}
		tag, err := native.Exec(ctx, "UPDATE meetings SET local = $1 WHERE local = $1", at)
		if err != nil || tag.RowsAffected() == 0 {
			t.Error("native write", tag, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !pgdb.Equal(stamp, pgtype.Timestamp{Time: at.UTC(), Valid: true}) || pgdb.Equal(stamp, pgtype.Timestamp{Time: at.Add(time.Second), Valid: true}) {
		t.Error("Equal compares the clock")
	}
}

type visit struct {
	ID        int64     `db:"id"`
	Visits    int64     `db:"visits"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
	SeenAt    time.Time `db:"seen_at"`
}

// PostgreSQL's clock must store the same instant in both column types, although the
// session's zone is far from UTC.
func TestAutomaticTimeZone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	config := testdb.Postgres(t).Config()
	config.ConnConfig.RuntimeParams["timezone"] = "Asia/Kathmandu"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, "CREATE TABLE visits (id bigint PRIMARY KEY, visits bigint NOT NULL DEFAULT 0, created_at timestamp NOT NULL, updated_at timestamp NOT NULL, seen_at timestamptz NOT NULL DEFAULT now())"); err != nil {
		t.Fatal(err)
	}
	db := pgdb.Wrap(pool)
	id, visits := arel.Column[*visit, int64]("id"), arel.Column[*visit, int64]("visits")
	s := pgStore[visit]("", "visits", []string{"id"}, []string{"id", "visits", "created_at", "updated_at"}, []string{"created_at", "updated_at"}).WithZonelessColumns("created_at", "updated_at")
	recent := func(step string, times ...time.Time) {
		t.Helper()
		for _, at := range times {
			if age := time.Since(at).Abs(); age > 5*time.Minute {
				t.Errorf("%s: %v is off by %v", step, at, age)
			}
		}
	}
	age := func() {
		t.Helper()
		if _, ageErr := pool.Exec(ctx, "UPDATE visits SET updated_at='2001-01-01'"); ageErr != nil {
			t.Fatal(ageErr)
		}
	}
	row, err := s.Create(ctx, db, id.Set(1))
	if err != nil {
		t.Fatal(err)
	}
	recent("create", row.CreatedAt, row.UpdatedAt, row.SeenAt)
	age()
	if row, err = s.Update(ctx, db, []any{1}, visits.Set(1)); err != nil {
		t.Fatal(err)
	}
	recent("update", row.UpdatedAt)
	age()
	if row, err = s.Touch(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	recent("touch", row.UpdatedAt)
	age()
	rows, err := s.UpsertAll(ctx, db, []record.Row[visit]{{id.Set(1), visits.Set(5)}, {id.Set(2), visits.Set(5)}}, record.UpsertOptions[visit]{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		recent("upsert", row.CreatedAt, row.UpdatedAt)
	}
}
