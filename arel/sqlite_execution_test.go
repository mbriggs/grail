package arel_test

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	_ "modernc.org/sqlite"
)

func TestSQLiteExecution(t *testing.T) {
	runCase := testcases.Expect(t, 7)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT);
 INSERT INTO posts VALUES (1,'a%_\'),(2,'axy\'),(3,'other');
`); err != nil {
		t.Fatal(err)
	}
	q := arel.From[post]("", "posts")
	id := arel.Column[post, int]("id")
	title := arel.TextColumn[post]("title")
	b := q.Where(id.In(2, 3))
	cross := arel.JoinOn[post](b.As("other"))
	paired := q.Join(cross.And(id.Expr().EqExpr(arel.Ref[post]("other", id))).And(id.Eq(2)))
	for _, tc := range []struct {
		name string
		want []int
		q    arel.Select[post]
	}{
		{name: "cross_with_predicates", q: paired, want: []int{2}},
		{name: "cross_original", q: q.Join(cross), want: []int{1, 1, 2, 2, 3, 3}},
		{name: "lower_literal", q: q.Where(title.Lower().Like(arel.EscapeLike(`a%_\`))), want: []int{1}},
		{name: "upper_prefix", q: q.Where(title.Upper().Like(arel.EscapeLike("A%") + "%")), want: []int{1}},
		{name: "wildcards", q: q.Where(title.Lower().Like("a__%")), want: []int{1, 2}},
		{name: "literal", q: q.Where(title.Like(arel.EscapeLike(`a%_\`))), want: []int{1}},
	} {
		runCase(tc.name, func(t *testing.T) {
			query, args, err := tc.q.Project(id).Order(id.Asc()).BuildFor(arel.SQLite)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := db.QueryContext(t.Context(), query, args...)
			if err != nil {
				t.Fatal(query, err)
			}
			defer func() {
				if closeErr := rows.Close(); closeErr != nil {
					t.Error(closeErr)
				}
			}()
			var got []int
			for rows.Next() {
				var v int
				if err := rows.Scan(&v); err != nil {
					t.Fatal(err)
				}
				got = append(got, v)
			}
			if err := rows.Err(); err != nil || !slices.Equal(got, tc.want) {
				t.Fatal(query, got, tc.want, err)
			}
		})
	}
	runCase("returning_all", func(t *testing.T) {
		query, args, err := arel.Update[post]("", "posts").Set(title.Set("updated")).Where(id.Eq(3)).Returning(sqlcore.AllColumns[post](), title.Upper()).BuildFor(arel.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		var key int
		var name, upper string
		if err := db.QueryRowContext(t.Context(), query, args...).Scan(&key, &name, &upper); err != nil || key != 3 || name != "updated" || upper != "UPDATED" {
			t.Fatal(query, key, name, upper, err)
		}
	})
}

func TestSQLiteParentReference(t *testing.T) {
	q := arel.From[post]("", "posts").As("_GRAIL_PARENT")
	id := arel.Column[post, int]("id")
	keys, foreign := []string{"id"}, []string{"parent_id"}
	args := []arel.Argument{arel.Arg("", "", 1)}
	badJoin, _ := sqlcore.JoinParent(q, "posts", "", keys, nil)
	for _, invalid := range []arel.Select[post]{
		badJoin,
		q.Where(sqlcore.References[post]("posts", keys, nil, args)),
		q.Where(sqlcore.References[post]("posts", keys, foreign, nil)),
		q.Where(sqlcore.References[post]("posts", nil, nil, nil)),
	} {
		if sql, args, err := invalid.BuildFor(arel.SQLite); err == nil || sql != "" || args != nil {
			t.Fatal(sql, args, err)
		}
	}
	one := q.Where(sqlcore.References[post]("posts", keys, foreign, args)).Project(id)
	keys[0], foreign[0], args[0] = "bad", "bad", arel.Arg("", "", 2)
	query, values, err := one.BuildFor(arel.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE posts(id INTEGER PRIMARY KEY, parent_id INTEGER); INSERT INTO posts VALUES(1,NULL),(2,1),(3,2)"); err != nil {
		t.Fatal(err)
	}
	var got int
	if err := db.QueryRowContext(t.Context(), query, values...).Scan(&got); err != nil || got != 2 {
		t.Fatal(query, got, err)
	}
}

func TestSQLiteUnsupported(t *testing.T) {
	q := arel.From[post]("", "posts")
	id := arel.Column[post, int]("id")
	for _, stmt := range []interface {
		BuildFor(arel.Dialect) (string, []any, error)
	}{
		arel.From[item]("", "items").Project(span.Lower()),
		arel.From[item]("", "items").Where(span.Upper().Gt(1)),
		q.Limit(-1), q.Offset(-1),
		arel.Insert[post]("", "posts").Values(id.Default()),
		arel.Update[post]("", "posts").Set(id.Default()),
	} {
		if text, args, err := stmt.BuildFor(arel.SQLite); err == nil || text != "" || args != nil {
			t.Errorf("unexpected SQL %s %v %v", text, args, err)
		}
	}
}

// Read a native default back through the driver, then use it as an
// equality key and the exclusive boundary of a keyset page.
func TestSQLiteTimestampBoundary(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(t.Context(), "CREATE TABLE events(id INTEGER PRIMARY KEY, at DATETIME DEFAULT CURRENT_TIMESTAMP); INSERT INTO events DEFAULT VALUES")
	if err != nil {
		t.Fatal(err)
	}
	var start time.Time
	if err := db.QueryRowContext(t.Context(), "SELECT at FROM events").Scan(&start); err != nil {
		t.Fatal(err)
	}
	at := arel.Ordered[post, time.Time]{Column: "at"}
	id := arel.Column[post, int]("id")
	q := arel.From[post]("", "events")
	zone := time.FixedZone("NPT", 5*3600+45*60)
	offsets := []time.Duration{0, 1, time.Microsecond, 123 * time.Millisecond, 123*time.Millisecond + 1, time.Second - 1, time.Second}
	for i, offset := range offsets {
		stamp := start.Add(offset).In(zone)
		if i > 0 {
			query, args, err := arel.Insert[post]("", "events").Values(at.Set(stamp)).BuildFor(arel.SQLite)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
				t.Fatal(err)
			}
		}
		query, args, err := q.Where(at.Eq(stamp)).Project(id).BuildFor(arel.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		var got int
		if err := db.QueryRowContext(t.Context(), query, args...).Scan(&got); err != nil || got != i+1 {
			t.Errorf("lookup %v: id %d, %v (args %v)", offset, got, err, args)
		}
	}
	var cursor time.Time
	for i, offset := range offsets {
		page := q.Project(id, at).Order(at.Asc()).Limit(1)
		if i > 0 {
			page = page.Where(at.Gt(cursor))
		}
		query, args, err := page.BuildFor(arel.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		var got int
		if err := db.QueryRowContext(t.Context(), query, args...).Scan(&got, &cursor); err != nil || got != i+1 || !cursor.Equal(start.Add(offset)) {
			t.Fatalf("page %d: id %d, time %v, %v", i, got, cursor, err)
		}
	}
}

func TestSQLiteCalendarDate(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE days(id INTEGER PRIMARY KEY, day DATE); INSERT INTO days VALUES(1,'2024-12-31'),(2,'2025-01-01'),(3,'2025-01-02')"); err != nil {
		t.Fatal(err)
	}
	d := sqlcore.SQLiteDateColumn[post]("day")
	id := arel.Column[post, int]("id")
	q := arel.From[post]("", "days").Project(id)
	if d.SetPtr(nil).Value() != nil {
		t.Fatal("expected NULL")
	}
	for _, at := range []time.Time{
		time.Date(2025, 1, 1, 0, 30, 0, 0, time.FixedZone("east", 9*3600)),
		time.Date(2025, 1, 1, 23, 30, 0, 0, time.FixedZone("west", -8*3600)),
	} {
		prev, next := at.AddDate(0, 0, -1), at.AddDate(0, 0, 1)
		if d.SetPtr(&at).Value() != "2025-01-01" {
			t.Fatal(at)
		}
		match := q.Where(d.Eq(at), d.Ne(prev), d.Gt(prev), d.Gte(at), d.Lt(next), d.Lte(at), d.Between(at, at), d.In(prev, at), d.NotIn(prev, next), d.IsDistinctFrom(next), d.IsNotDistinctFrom(at))
		order := q.InOrderOf(arel.Values(d, next).ThenGroup(at).Then(prev))
		e := d.Expr()
		expr := q.Where(e.Eq(at), e.Ne(prev), e.Gt(prev), e.Gte(at), e.Lt(next), e.Lte(at), e.Between(at, at), e.In(prev, at), e.NotIn(prev, next), e.IsDistinctFrom(next), e.IsNotDistinctFrom(at))
		qualified := q.Where(arel.Ref[post]("days", d).Eq(at), sqlcore.CalendarDate(e).Eq(at), d.Coalesce(d).Eq(at))
		grouped := q.GroupBy(id).Having(d.Min().Eq(at), d.Max().Eq(at))
		one := q.Where(id.Eq(2))
		scalar := one.Where(
			arel.Scalar[post](d.SelectFrom(one)).Eq(at),
			arel.Scalar[post](sqlcore.Nullable(e.SelectFrom(one))).Eq(&at),
			arel.Scalar[post](arel.Minimum(q, d)).Eq(&prev),
			arel.Scalar[post](arel.Maximum(q, d)).Eq(&next),
			arel.Scalar[post](arel.Maximum(q.Where(id.Eq(0)), d)).IsNotDistinctFrom(nil),
		)
		for _, tc := range []struct {
			want  string
			query arel.Select[post]
		}{
			{query: match, want: "2"}, {query: expr, want: "2"}, {query: qualified, want: "2"}, {query: grouped, want: "2"}, {query: order, want: "3,2,1"}, {query: q.InOrderOf(arel.Values(e, prev, at, next)), want: "1,2,3"},
			{query: scalar, want: "2"},
		} {
			stmt, args, err := tc.query.BuildFor(arel.SQLite)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if err := db.QueryRowContext(t.Context(), "SELECT group_concat(id) FROM ("+stmt+")", args...).Scan(&got); err != nil || got != tc.want {
				t.Fatal(at, stmt, args, got, err)
			}
		}
	}
}

func TestCalendarDateDialect(t *testing.T) {
	at := time.Date(2025, 1, 1, 0, 30, 0, 0, time.FixedZone("east", 9*3600))
	instant := arel.Column[post, time.Time]("created_at")
	day := sqlcore.CalendarDate(instant.Expr())
	p := day.Eq(at)
	posts := arel.From[post]("", "posts")
	q := posts.Where(p, p, instant.Eq(at), arel.Scalar[post](arel.Maximum(posts, day)).Eq(&at))
	for _, tc := range []struct {
		day, stamp any
		dialect    arel.Dialect
	}{
		{dialect: arel.PostgreSQL, day: at, stamp: at},
		{dialect: arel.SQLite, day: "2025-01-01", stamp: "2024-12-31 15:30:00"},
	} {
		stmt, args, err := q.BuildFor(tc.dialect)
		if err != nil || !slices.Equal(args, []any{tc.day, tc.stamp, tc.day}) {
			t.Fatal(stmt, args, err)
		}
	}
}

func TestSQLiteMatchKeysAlias(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	defer testcases.Close(t, db)
	_, err = db.ExecContext(ctx, `CREATE TABLE items (column1 INTEGER PRIMARY KEY);
		INSERT INTO items VALUES (10), (20)`)
	must(t, err)
	keys := [][]arel.Argument{{arel.Arg("", "", 20)}, {arel.Arg("", "", 10)}}
	for _, alias := range []string{"items", "_grail_keys", "_Grail_Keys"} {
		q := arel.From[item]("", "items").As(alias)
		query, args, err := sqlcore.MatchKeysFor(q, arel.SQLite, "", []string{"column1"}, keys)
		must(t, err)
		rows, err := db.QueryContext(ctx, query, args...)
		must(t, err)
		defer func() { must(t, rows.Close()) }()
		got := map[int]int{}
		for rows.Next() {
			var pos, key int
			must(t, rows.Scan(&pos, &key))
			got[pos] = key
		}
		must(t, rows.Err())
		if len(got) != 2 || got[0] != 20 || got[1] != 10 {
			t.Fatal(query, got)
		}
	}
}

func TestAssociationJoinAliases(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	defer testcases.Close(t, db)
	_, err = db.ExecContext(ctx, `CREATE TABLE posts (id INTEGER PRIMARY KEY, parent_id INTEGER);
		INSERT INTO posts VALUES (1,NULL),(2,1),(3,1),(4,2)`)
	must(t, err)
	posts := arel.From[post]("", "posts")
	id := arel.Column[post, int]("id")
	keys, foreign := []string{"id"}, []string{"parent_id"}
	one := posts.Where(id.Eq(1))
	child := posts.Join(arel.JoinOn[post](one.As("_GRAIL_CHILD")))
	count := sqlcore.AssociationCount[post](child, "", keys, foreign)
	query, args, err := one.Project(count).BuildFor(arel.SQLite)
	must(t, err)
	var n int
	must(t, db.QueryRowContext(ctx, query, args...).Scan(&n))
	if n != 2 {
		t.Fatal(query, args, n)
	}

	joined := posts.Join(arel.JoinOn[post](one.As("_GRAIL_PARENT")))
	joined, parent := sqlcore.JoinParent(joined, "posts", "", keys, foreign)
	query, args, err = joined.Where(arel.Ref[post](parent, id).Eq(2)).Project(id).BuildFor(arel.SQLite)
	must(t, err)
	must(t, db.QueryRowContext(ctx, query, args...).Scan(&n))
	if n != 4 {
		t.Fatal(query, args, n)
	}

	// The caller named this join explicitly. Renaming it behind the caller's
	// back would invalidate references to its projected columns.
	shadow := posts.Join(arel.JoinOn[post](one.As("OWNER")))
	count = sqlcore.AssociationCount[post](shadow, "", keys, foreign)
	q := posts.As("owner").Project(count)
	if sql, _, buildForErr := q.BuildFor(arel.SQLite); buildForErr == nil || sql != "" {
		t.Fatal("accepted shadowed correlation", sql, buildForErr)
	}
	_, _, err = q.BuildFor(arel.PostgreSQL)
	must(t, err)
}

func TestReferencedCount(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	defer testcases.Close(t, db)
	// Both SQLite rules matter. Integer affinity would match '01' too,
	// while BINARY collation would miss 'News' entirely.
	_, err = db.ExecContext(ctx, `CREATE TABLE channels (tenant TEXT, code TEXT COLLATE NOCASE, PRIMARY KEY(tenant,code));
		CREATE TABLE subscriptions (tenant INTEGER, code TEXT, FOREIGN KEY(tenant,code) REFERENCES channels);
		INSERT INTO channels VALUES ('01','News'),('1','News');
		INSERT INTO subscriptions VALUES (1,'news')`)
	must(t, err)
	type subscription struct{}
	type channel struct{}
	foreign := []string{"tenant", "code"}
	target := arel.From[channel]("", "channels")
	count := sqlcore.ReferencedCount[subscription](target, "", foreign, foreign)
	foreign[0] = "changed"
	query, args, err := arel.From[subscription]("", "subscriptions").Project(count).BuildFor(arel.SQLite)
	must(t, err)
	var n int
	must(t, db.QueryRowContext(ctx, query, args...).Scan(&n))
	if n != 1 {
		t.Fatal(query, n)
	}
}

// A threshold check must survive projection through a derived table.
// Selling two units leaves the second item exactly at its minimum.
func TestProjectedStockThreshold(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	ctx := t.Context()
	if _, err = db.ExecContext(ctx, `CREATE TABLE stock(units INTEGER, minimum INTEGER);
 INSERT INTO stock VALUES (4,3), (5,3), (6,3)`); err != nil {
		t.Fatal(err)
	}
	type stock struct{}
	units := arel.NumericColumn[stock, int, int64, float64]("units")
	minimum := arel.Column[stock, int]("minimum")
	reorder := units.Sub(2).LtExpr(minimum)
	forecast := arel.From[stock]("", "stock").Project(units, reorder.As("needs order"))
	low := arel.Column[stock, bool]("needs order")
	query, args, err := arel.Derived(forecast, "forecast").
		Project(low.Eq(true)).Order(units.Asc()).BuildFor(arel.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatal(query, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	var got []bool
	for rows.Next() {
		var needed bool
		if scanErr := rows.Scan(&needed); scanErr != nil {
			t.Fatal(scanErr)
		}
		got = append(got, needed)
	}
	if readErr := rows.Err(); readErr != nil || !slices.Equal(got, []bool{true, false, false}) {
		t.Fatal(query, got, readErr)
	}
}
