package pg_test

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

type buyer struct {
	ID    int64
	Name  string
	Team  int64
	Score *int64
}

type purchase struct {
	ID    int64
	Buyer int64
}

type (
	buyerIs    = arel.Predicate[*buyer]
	conditions = map[string]buyerIs
)

var (
	buyerID    = arel.Ordered[*buyer, int64]{Column: "id"}
	buyerName  = arel.TextColumn[*buyer]("name")
	buyerTeam  = arel.Ordered[*buyer, int64]{Column: "team"}
	buyerScore = arel.Ordered[*buyer, int64]{Column: "score"}
	buyerOf    = arel.Ordered[*purchase, int64]{Column: "buyer"}
)

// eachEngine runs check with the same rows on both databases. The columns
// named true and false would change the meaning of a bare TRUE on SQLite.
func eachEngine(t *testing.T, check func(*testing.T, record.DB, record.Table[buyer], record.Table[purchase])) {
	t.Helper()
	setup := []string{
		`CREATE TABLE buyers(id bigint PRIMARY KEY, name text, team bigint, score bigint, "true" bigint DEFAULT 0, "false" bigint DEFAULT 1)`,
		`CREATE TABLE purchases(id bigint PRIMARY KEY, buyer bigint)`,
		`INSERT INTO buyers(id, name, team, score) VALUES (4,'Di',1,NULL),(1,'Al',1,5),(3,'Cy',2,9),(2,'Bo',1,0)`,
		`INSERT INTO purchases VALUES (1,1),(2,1),(3,4)`,
	}
	run := func(t *testing.T, db record.DB, buyers record.Table[buyer], purchases record.Table[purchase]) {
		t.Helper()
		for _, statement := range setup {
			if _, err := db.Exec(t.Context(), statement); err != nil {
				t.Fatal(err)
			}
		}
		check(t, db, buyers, purchases)
	}
	t.Run("SQLite", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testcases.Close(t, db) })
		db.SetMaxOpenConns(1)
		run(t, sqlite.Wrap(db), sqliteTable(testDefinition[buyer]("", "buyers")), sqliteTable(testDefinition[purchase]("", "purchases")))
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		run(t, pgdb.Wrap(testdb.Postgres(t)), record.NewTable(testDefinition[buyer]("", "buyers")), record.NewTable(testDefinition[purchase]("", "purchases")))
	})
}

func hasPurchase(purchases record.Table[purchase]) buyerIs {
	return arel.Exists[*buyer](purchases.Where(buyerOf.Expr().EqExpr(arel.Ref[*purchase]("buyers", buyerID))))
}

func TestConditionCounts(t *testing.T) {
	eachEngine(t, func(t *testing.T, db record.DB, buyers record.Table[buyer], purchases record.Table[purchase]) {
		repeat := arel.Exists[*buyer](purchases.Where(buyerOf.Expr().EqExpr(arel.Ref[*purchase]("buyers", buyerID))).
			GroupBy(arel.ColumnOf(buyerOf)).Having(arel.Count[*purchase]().Gt(1)))
		tests := conditions{
			"all": arel.True[*buyer](), "low": buyerScore.Lt(6), "not low": buyerScore.Lt(6).Not(),
			"bought": hasPurchase(purchases), "repeat": repeat, "named": buyerName.In("Al", "Cy"), "no exclusions": buyerName.NotIn(),
			"nobody": buyerName.Eq("Ed"), "none": buyerName.In(), "either": buyerScore.Lt(1).Or(buyerScore.Gt(8)),
		}
		for _, tc := range []struct {
			name string
			src  arel.Scope[*buyer]
			want map[string]int64
		}{
			// Di has no score, so Di counts as neither low nor not low.
			{"every row", buyers, map[string]int64{"all": 4, "low": 2, "not low": 1, "bought": 2, "repeat": 1, "named": 2, "nobody": 0, "none": 0, "no exclusions": 4, "either": 2}},
			{"team", buyers.Where(buyerTeam.Eq(1)).Order(buyerName.Asc()), map[string]int64{"all": 3, "low": 2, "not low": 0, "bought": 2, "repeat": 1, "named": 1, "nobody": 0, "none": 0, "no exclusions": 3, "either": 1}},
			{"relation", record.RelationOf(buyers.Where(buyerTeam.Eq(2))), map[string]int64{"all": 1, "low": 0, "not low": 1, "bought": 0, "repeat": 0, "named": 1, "nobody": 0, "none": 0, "no exclusions": 1, "either": 1}},
			{"no rows", buyers.Where(buyerID.Gt(9)), map[string]int64{"all": 0, "low": 0, "not low": 0, "bought": 0, "repeat": 0, "named": 0, "nobody": 0, "none": 0, "no exclusions": 0, "either": 0}},
			{"plain select", arel.From[*buyer]("", "buyers").Where(buyerTeam.Eq(1)), map[string]int64{"all": 3, "low": 2, "not low": 0, "bought": 2, "repeat": 1, "named": 1, "nobody": 0, "none": 0, "no exclusions": 3, "either": 1}},
		} {
			got, err := record.Counts(t.Context(), db, tc.src, tests)
			if err != nil || !maps.Equal(got, tc.want) {
				t.Errorf("%s: %v, %v; want %v", tc.name, got, err, tc.want)
			}
		}
		// Each count must equal the ordinary query it replaces.
		got, err := record.Counts(t.Context(), db, buyers, tests)
		if err != nil {
			t.Fatal(err)
		}
		for name, test := range tests {
			if n, countErr := buyers.Where(test).Count(t.Context(), db); countErr != nil || n != got[name] {
				t.Errorf("%s: %d, Count %d, %v", name, got[name], n, countErr)
			}
		}
		joined := buyers.Join(arel.On(buyerID, arel.Query(purchases), buyerOf))
		got, err = record.Counts(t.Context(), db, joined, conditions{"all": arel.True[*buyer](), "Al": buyerName.Eq("Al")})
		if err != nil || got["all"] != 3 || got["Al"] != 2 {
			t.Errorf("joined rows: %v, %v", got, err)
		}
	})
}

func TestMatches(t *testing.T) {
	eachEngine(t, func(t *testing.T, db record.DB, buyers record.Table[buyer], purchases record.Table[purchase]) {
		ctx := t.Context()
		tests := conditions{"bought": hasPurchase(purchases), "low": buyerScore.Lt(6), "high": buyerScore.Lt(6).Not()}
		m, err := record.Matches(ctx, db, buyers.Order(buyerName.Desc()), buyerID, tests)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			names []string
			want  []int64
		}{
			{nil, []int64{4, 3, 2, 1}},
			{[]string{"bought"}, []int64{4, 1}},
			{[]string{"low"}, []int64{2, 1}},
			{[]string{"high"}, []int64{3}},
			{[]string{"low", "bought", "low"}, []int64{1}},
			{[]string{"low", "high"}, []int64{}},
		} {
			ids, allErr := m.All(tc.names...)
			n, countErr := m.Count(tc.names...)
			if allErr != nil || countErr != nil || !slices.Equal(ids, tc.want) || n != int64(len(tc.want)) {
				t.Errorf("%v: %v and %d, %v, %v; want %v", tc.names, ids, n, allErr, countErr, tc.want)
			}
			for id := range int64(6) {
				if ok, hasErr := m.Has(id, tc.names...); hasErr != nil || ok != slices.Contains(tc.want, id) {
					t.Errorf("Has(%d, %v) = %v, %v", id, tc.names, ok, hasErr)
				}
			}
		}
		page, err := record.Matches(ctx, db, buyers.Order(buyerID.Asc()).Offset(1).Limit(2), buyerID, tests)
		if err != nil {
			t.Fatal(err)
		}
		if ids, allErr := page.All(); allErr != nil || !slices.Equal(ids, []int64{2, 3}) {
			t.Error("page:", ids, allErr)
		}
		names, err := record.Matches(ctx, db, buyers, buyerName, nil)
		if err != nil {
			t.Fatal(err)
		}
		if ok, hasErr := names.Has("Cy"); hasErr != nil || !ok {
			t.Error("a text key:", ok, hasErr)
		}

		// More conditions than one machine word holds.
		many := conditions{}
		for i := range int64(130) {
			many[fmt.Sprint(i)] = buyerID.Eq(i)
		}
		wide, err := record.Matches(ctx, db, buyers, buyerID, many)
		if err != nil {
			t.Fatal(err)
		}
		for i := range int64(130) {
			n, err := wide.Count(fmt.Sprint(i))
			if want := i >= 1 && i <= 4; err != nil || (n == 1) != want {
				t.Fatal(i, n, err)
			}
		}
	})
}

// laxKey ignores NULL when it scans, as github.com/google/uuid does.
type laxKey struct{ N int64 }

func (k *laxKey) Scan(value any) error {
	if n, ok := value.(int64); ok {
		k.N = n
	}
	return nil
}

func TestMatchesKeys(t *testing.T) {
	eachEngine(t, func(t *testing.T, db record.DB, buyers record.Table[buyer], purchases record.Table[purchase]) {
		ctx := t.Context()
		joined := buyers.Join(arel.On(buyerID, arel.Query(purchases), buyerOf))
		if _, err := record.Matches(ctx, db, joined, buyerID, nil); err == nil || !strings.Contains(err.Error(), "key 1 twice") {
			t.Error("a repeated key:", err)
		}
		if _, err := record.Matches(ctx, db, buyers, buyerScore, nil); err == nil {
			t.Error("read a NULL key into an integer")
		}
		nullable := arel.Column[*buyer, pgtype.Int8]("score")
		if _, err := record.Matches(ctx, db, buyers, nullable, nil); err == nil || !strings.Contains(err.Error(), "NULL key") {
			t.Error("a nullable key type:", err)
		}
		lax := arel.Column[*buyer, laxKey]("score")
		if _, err := record.Matches(ctx, db, buyers, lax, nil); err == nil || !strings.Contains(err.Error(), "NULL key") {
			t.Error("a type that hides NULL:", err)
		}
	})
}

func TestMatchesUUID(t *testing.T) {
	db := pgdb.Wrap(testdb.Postgres(t))
	if _, err := db.Exec(t.Context(), `CREATE TABLE tokens(id uuid); INSERT INTO tokens VALUES ('00000000-0000-0000-0000-000000000007')`); err != nil {
		t.Fatal(err)
	}
	type token struct{ ID pgtype.UUID }
	id := arel.Column[*token, pgtype.UUID]("id")
	m, err := record.Matches(t.Context(), db, record.NewTable(testDefinition[token]("", "tokens")), id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := m.Has(pgtype.UUID{Bytes: [16]byte{15: 7}, Valid: true}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := db.Exec(t.Context(), "INSERT INTO tokens VALUES (NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := record.Matches(t.Context(), db, record.NewTable(testDefinition[token]("", "tokens")), id, nil); err == nil || !strings.Contains(err.Error(), "NULL key") {
		t.Fatal(err)
	}
}

func deeperID(purchases record.Table[purchase]) arel.Expr[*purchase, int64] {
	return arel.Scalar[*purchase](arel.Column[*purchase, int64]("id").SelectFrom(purchases.As("deeper").Limit(1)))
}

// An aggregate that belongs to the subquery must leave one row per buyer. A
// column of a still deeper query doesn't change whose aggregate it is.
func TestSubqueryAggregates(t *testing.T) {
	eachEngine(t, func(t *testing.T, db record.DB, buyers record.Table[buyer], purchases record.Table[purchase]) {
		outer := arel.Ref[*purchase]("buyers", buyerID)
		correlated := arel.Scalar[*purchase](arel.Ref[*purchase]("purchases", buyerOf).AddExpr(buyerOf.Expr()).SelectFrom(purchases.As("deeper").Limit(1)))
		for name, value := range map[string]arel.Expr[*purchase, int64]{
			"rows": arel.Count[*purchase](), "own": buyerOf.Expr().Max(), "mixed": outer.AddExpr(buyerOf.Expr()).Max(),
			"deeper": deeperID(purchases).Max(), "correlated": correlated.Max(), "outer beside correlated": outer.AddExpr(correlated).Max(),
		} {
			m, err := record.Matches(t.Context(), db, buyers, buyerID, conditions{"yes": arel.Scalar[*buyer](value.SelectFrom(purchases)).Gt(0)})
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			all, allErr := m.Count()
			yes, yesErr := m.Count("yes")
			if allErr != nil || yesErr != nil || all != 4 || yes != 4 {
				t.Errorf("%s: %d rows, %d match, %v, %v", name, all, yes, allErr, yesErr)
			}
		}
	})
}

// A nil handle panics if a refused or empty request reaches the database.
func TestConditionsWithoutQuery(t *testing.T) {
	ctx := t.Context()
	for _, buyers := range []record.Table[buyer]{sqliteTable(testDefinition[buyer]("", "buyers")), record.NewTable(testDefinition[buyer]("", "buyers"))} {
		low := conditions{"low": buyerScore.Lt(6)}
		counts, err := record.Counts(ctx, nil, buyers.None(), low)
		if err != nil || !maps.Equal(counts, map[string]int64{"low": 0}) {
			t.Error("None:", counts, err)
		}
		if counts, err = record.Counts(ctx, nil, buyers, nil); err != nil || counts == nil || len(counts) != 0 {
			t.Error("no names:", counts, err)
		}
		for _, src := range []arel.Scope[*buyer]{buyers.None(), buyers.Limit(0)} {
			m, err := record.Matches(ctx, nil, src, buyerID, low)
			if err != nil {
				t.Fatal(err)
			}
			if ids, err := m.All("low"); err != nil || ids == nil || len(ids) != 0 {
				t.Error("empty scope:", ids, err)
			}
			// A misspelled name is an error even though no row can match.
			_, allErr := m.All("lwo")
			_, countErr := m.Count("low", "lwo")
			_, hasErr := m.Has(1, "lwo")
			for _, err := range []error{allErr, countErr, hasErr} {
				if err == nil || !strings.Contains(err.Error(), `no condition named "lwo"`) {
					t.Error("unknown name:", err)
				}
			}
		}

		all := record.RelationOf(buyers.Collection)
		for name, src := range map[string]arel.Scope[*buyer]{
			"group": all.GroupBy(arel.ColumnOf(buyerTeam)), "having": all.Having(arel.Count[*buyer]().Gt(1)),
			"distinct": all.Distinct(), "distinct on": all.DistinctOn(arel.ColumnOf(buyerTeam)), "lock": buyers.ForUpdate(),
			"nil": nil, "bad order": buyers.Order(arel.Expr[*buyer, int64]{}.Asc()).None(),
		} {
			if _, err := record.Counts(ctx, nil, src, low); err == nil {
				t.Error("Counts accepted", name)
			}
			if _, err := record.Matches(ctx, nil, src, buyerID, low); err == nil {
				t.Error("Matches accepted", name)
			}
		}
		for name, src := range map[string]arel.Scope[*buyer]{"limit": buyers.Limit(2), "zero limit": buyers.Limit(0), "offset": buyers.Offset(1)} {
			if _, err := record.Counts(ctx, nil, src, low); err == nil || !strings.Contains(err.Error(), "before paging") {
				t.Error(name, err)
			}
		}
		one := arel.Count[*buyer]()
		// SQL gives these aggregates to the buyers, although a subquery holds them.
		purchases := record.NewTable(testDefinition[purchase]("", "purchases"))
		outer := arel.Ref[*purchase]("buyers", buyerID).Max()
		hidden := arel.Ref[*purchase]("buyers", buyerID).AddExpr(deeperID(purchases)).Max()
		nested := arel.Ref[*purchase]("buyers", buyerID).AddExpr(arel.Scalar[*purchase](buyerOf.Expr().Max().SelectFrom(purchases.As("deeper")))).Max()
		// The inner aggregate reads its own rows, but the outer one reads only the buyers.
		around := arel.Scalar[*purchase](arel.Ref[*purchase]("buyers", buyerID).AddExpr(buyerOf.Expr()).Max().SelectFrom(purchases.As("deeper"))).Max()
		wrapped := arel.Scalar[*purchase](arel.Ref[*purchase]("buyers", buyerID).SelectFrom(purchases.As("deeper").Limit(1))).Max()
		for name, test := range map[string]buyerIs{
			"empty": {}, "aggregate": one.Gt(0), "column aggregate": buyerScore.Expr().Max().Eq(9),
			"combined": buyerID.Gt(0).And(one.Gt(0).Not()), "compared": buyerID.Expr().LtExpr(one),
			"outer scalar": arel.Scalar[*buyer](outer.SelectFrom(purchases)).Gt(0), "hidden outer": arel.Scalar[*buyer](hidden.SelectFrom(purchases)).Gt(0), "nested outer": arel.Scalar[*buyer](nested.SelectFrom(purchases)).Gt(0),
			"around another":   arel.Scalar[*buyer](around.SelectFrom(purchases)).Gt(0),
			"wrapped outer":    arel.Scalar[*buyer](wrapped.SelectFrom(purchases)).Gt(0),
			"outer membership": buyerID.InQuery(outer.SelectFrom(purchases)),
			"outer having":     arel.Exists[*buyer](arel.Query(purchases).GroupBy(arel.ColumnOf(buyerOf)).Having(outer.Gt(0))),
		} {
			_, countsErr := record.Counts(ctx, nil, buyers.None(), conditions{"wrong": test, "low": buyerScore.Lt(6)})
			_, matchesErr := record.Matches(ctx, nil, buyers.None(), buyerID, conditions{"wrong": test, "low": buyerScore.Lt(6)})
			for _, err := range []error{countsErr, matchesErr} {
				if err == nil || !strings.HasPrefix(err.Error(), `condition "wrong": `) {
					t.Error(name, err)
				}
			}
		}
		if _, err := record.Matches(ctx, nil, buyers.Order(one.Desc()).None(), buyerID, low); err == nil {
			t.Error("Matches accepted an aggregate order")
		}
	}
}

// otherEngine has no connection, so a query on it panics.
type otherEngine struct{ record.DB }

func (otherEngine) Dialect() arel.Dialect { return arel.PostgreSQL }

func TestConditionsRefuseTypes(t *testing.T) {
	ctx := t.Context()
	buyers := sqliteTable(testDefinition[buyer]("", "buyers"))
	_, timeErr := record.Matches(ctx, nil, buyers.None(), arel.Column[*buyer, time.Time]("id"), nil)
	_, numericErr := record.Matches(ctx, nil, buyers.None(), arel.Column[*buyer, pgtype.Numeric]("id"), nil)
	_, pointerErr := record.Matches(ctx, nil, buyers.None(), arel.Column[*buyer, *int64]("id"), nil)
	_, intervalErr := record.Matches(ctx, nil, buyers.None(), arel.Column[*buyer, pgtype.Interval]("id"), nil)
	_, rangeErr := record.Matches(ctx, nil, buyers.None(), arel.Column[*buyer, pgtype.Range[pgtype.Int4]]("id"), nil)
	_, floatErr := record.Matches(ctx, nil, buyers.None(), arel.Column[*buyer, float64]("id"), nil)
	for _, err := range []error{timeErr, numericErr, pointerErr, intervalErr, rangeErr, floatErr} {
		if err == nil || !strings.Contains(err.Error(), "can't compare keys") {
			t.Error(err)
		}
	}
	if _, err := record.Matches[buyer, int64](ctx, nil, buyers.None(), nil, nil); err == nil {
		t.Error("accepted a missing key")
	}
	postgres := otherEngine{}
	_, countsErr := record.Counts(ctx, postgres, buyers.Collection, conditions{})
	_, matchesErr := record.Matches(ctx, postgres, record.RelationOf(buyers.Collection), buyerID, nil)
	for _, err := range []error{countsErr, matchesErr} {
		if !errors.Is(err, record.ErrDialectMismatch) {
			t.Error(err)
		}
	}
}
