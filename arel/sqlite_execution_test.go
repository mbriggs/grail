package arel_test

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"grail/arel"
	_ "modernc.org/sqlite"
)

func TestSQLiteExecution(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT);
 INSERT INTO posts VALUES (1,'a%_\'),(2,'axy\'),(3,'other');
 CREATE TABLE copies(id INTEGER PRIMARY KEY); INSERT INTO copies VALUES(1)`); err != nil {
		t.Fatal(err)
	}
	q := arel.From[post]("", "posts")
	id := arel.Column[post, int]("id")
	title := arel.SQLiteTextColumn[post]("title")
	a, b := q.Where(id.In(1, 2)), q.Where(id.In(2, 3))
	walk := arel.From[post]("", "walk")
	step := walk.Project(id.Expr().Add(1).As("id")).Where(id.In(1, 2))
	for _, tc := range []struct {
		name string
		q    arel.Select[post]
		want []int
	}{
		{"union", a.Union(b), []int{1, 2, 3}},
		{"union_all", a.UnionAll(b), []int{1, 2, 2, 3}},
		{"intersect", a.Intersect(b), []int{2}},
		{"except", a.Except(b), []int{1}},
		{"pages", a.Order(id.Desc()).Limit(1).UnionAll(b.Order(id.Asc()).Offset(1)), []int{2, 3}},
		{"recursive", walk.WithRecursive(arel.Recursive("walk", q.Project(id).Where(id.Eq(1)), step)), []int{1, 2, 3}},
		{"recursive_join", walk.WithRecursive(arel.Recursive("walk", q.Where(id.Eq(1)), q.Join(arel.JoinOn(walk, id.Expr().EqExpr(arel.Ref[post]("walk", id).Add(1)))))), []int{1, 2, 3}},
		{"literal", q.Where(title.Like(arel.EscapeLike(`a%_\`))), []int{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, args, err := tc.q.Project(id).Order(id.Asc()).BuildFor(arel.SQLite)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := db.Query(query, args...)
			if err != nil {
				t.Fatal(query, err)
			}
			defer rows.Close()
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
	t.Run("insert_select", func(t *testing.T) {
		query, args, err := arel.Insert[post]("", "copies").FromSelect(q.Project(id), id).OnConflict(id).BuildFor(arel.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		res, err := db.Exec(query, args...)
		if err != nil {
			t.Fatal(query, err)
		}
		if n, err := res.RowsAffected(); n != 2 || err != nil {
			t.Fatal(n, err)
		}
	})
}

func TestSQLiteUnsupported(t *testing.T) {
	q := arel.From[post]("", "posts")
	id := arel.Column[post, int]("id")
	for _, stmt := range []interface {
		BuildFor(arel.Dialect) (string, []any, error)
	}{
		q.GroupBy(arel.Dimension[post](id, id)), q.IntersectAll(q), q.ExceptAll(q), q.Limit(-1), q.Offset(-1),
		arel.Insert[post]("", "posts").Values(id.Default()),
		arel.Update[post]("", "posts").Set(id.Default()),
		arel.Delete[post]("", "posts").From(arel.Named("other", q)),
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
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("CREATE TABLE events(id INTEGER PRIMARY KEY, at DATETIME DEFAULT CURRENT_TIMESTAMP); INSERT INTO events DEFAULT VALUES")
	if err != nil {
		t.Fatal(err)
	}
	var start time.Time
	if err := db.QueryRow("SELECT at FROM events").Scan(&start); err != nil {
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
			if _, err := db.Exec(query, args...); err != nil {
				t.Fatal(err)
			}
		}
		query, args, err := q.Where(at.Eq(stamp)).Project(id).BuildFor(arel.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		var got int
		if err := db.QueryRow(query, args...).Scan(&got); err != nil || got != i+1 {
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
		if err := db.QueryRow(query, args...).Scan(&got, &cursor); err != nil || got != i+1 || !cursor.Equal(start.Add(offset)) {
			t.Fatalf("page %d: id %d, time %v, %v", i, got, cursor, err)
		}
	}
}
