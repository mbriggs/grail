package models

import (
	"context"
	"database/sql"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"math"
	"math/big"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type counted struct {
	record.DB
	n     int
	binds int
}

func (db *counted) Query(ctx context.Context, sql string, args ...any) (record.Rows, error) {
	db.n++
	db.binds += len(args)
	return db.DB.Query(ctx, sql, args...)
}

func TestNumericKey(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	price := func() pgtype.Numeric {
		return pgtype.Numeric{Int: big.NewInt(125), Exp: -2, Valid: true}
	}
	if rows, err := record.RelationOf(Prices.Collection).FindMany(ctx, pool, Prices.Key(price()), Prices.Key(price())); err != nil || len(rows) != 1 {
		t.Errorf("duplicate keys: %v, %v", rows, err)
	}
	// Equivalent scales must share one key before grouping and pagination.
	scaled := pgtype.Numeric{Int: big.NewInt(1250), Exp: -3, Valid: true}
	grouped := record.RelationOf(Prices.Collection).Join(Prices.Quotes.Join("offers")).GroupBy(arel.ColumnOf(Prices.Amount)).Having(arel.ColumnOf(Prices.Amount).Count().Eq(1))
	if rows, err := grouped.FindMany(ctx, pool, Prices.Key(price()), Prices.Key(scaled), Prices.Key(price())); err != nil || len(rows) != 1 || rows[0].Amount.Int.Cmp(big.NewInt(125)) != 0 {
		t.Fatal("grouped numeric keys", rows, err)
	}
	amount := price()
	key := Prices.Key(amount)
	scope := Prices.Quotes.For(&Price{Amount: amount})
	err = pg.Wrap(conn).Transaction(ctx, func(tx record.Tx) error {
		if _, err := Prices.Touch(ctx, tx, amount); err != nil {
			return err
		}
		amount.Int.SetInt64(225)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := record.RelationOf(Prices.Collection).FindMany(ctx, pool, key); err != nil || len(rows) != 1 || rows[0].Amount.Int.Int64() != 125 {
		t.Errorf("retained key: %v, %v", rows, err)
	}
	if quote, err := scope.First(ctx, pool); err != nil || quote.ID != 1 {
		t.Errorf("retained scope: %v, %v", quote, err)
	}
	if rows, err := Prices.Where(Prices.UpdatedAt.IsNotNull()).All(ctx, pool); err != nil || len(rows) != 1 || rows[0].Amount.Int.Int64() != 125 {
		t.Errorf("retained touch: %v, %v", rows, err)
	}
}

func TestRetainedArrayKeys(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	parts := [][]byte{[]byte("abc"), []byte("def")}
	segment := Segments.Key(parts)
	others := record.RelationOf(Segments.Collection).Excluding(Segment{Parts: parts})
	parts[0][0] = 'x'
	parts[1] = nil
	if found, err := record.RelationOf(Segments.Collection).FindMany(ctx, pool, segment); err != nil || len(found) != 1 {
		t.Fatal("retained bytea array", found, err)
	}

	if n, err := others.Count(ctx, pool); err != nil || n != 0 {
		t.Errorf("retained bytea array exclusion: %d, %v", n, err)
	}

	path := []int32{1, 2}
	key := Routes.Key(path)
	otherRoutes := record.RelationOf(Routes.Collection).Excluding(Route{Path: path})
	stops := Routes.Stops.For(&Route{Path: path})
	err = pg.Wrap(conn).Transaction(ctx, func(tx record.Tx) error {
		if _, err := Routes.Touch(ctx, tx, path); err != nil {
			return err
		}
		path[0] = 3
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := record.RelationOf(Routes.Collection).FindMany(ctx, pool, key, Routes.Key([]int32{1, 2}))
	if err != nil || len(rows) != 1 || rows[0].Contains != "north" {
		t.Errorf("retained key: %v, %v", rows, err)
	}
	stop, err := stops.First(ctx, pool)
	if err != nil || stop.ID != 1 {
		t.Errorf("retained scope: %v, %v", stop, err)
	}
	touched, err := Routes.Where(Routes.UpdatedAt.IsNotNull()).All(ctx, pool)
	if err != nil || len(touched) != 1 || touched[0].Contains != "north" {
		t.Errorf("touch: %v, %v", touched, err)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if n, err := otherRoutes.UpdateAll(ctx, pg.Wrap(tx), Routes.ContainsColumn.Set("changed")); err != nil || n != 1 {
		t.Fatal("excluded write", n, err)
	}
	if changed, err := record.RelationOf(Routes.Collection).Where(Routes.ContainsColumn.Eq("changed")).Sole(ctx, pg.Wrap(tx)); err != nil || len(changed.Path) != 2 || changed.Path[0] != 3 {
		t.Errorf("exclusion changed the wrong route: %v, %v", changed, err)
	}
}

func TestLoad(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	handle := pg.Wrap(tx)
	db := &counted{DB: handle}
	if ok, err := record.RelationOf(Routes.Collection).Where(Routes.ContainsColumn.Eq("north")).Contains(ctx, handle, Route{Path: []int32{1, 2}}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := record.RelationOf(Routes.Collection).Contains(ctx, handle, Route{Path: []int32{2, 1}}); err != nil || ok {
		t.Fatal(ok, err)
	}
	if routes, err := record.RelationOf(Routes.Collection).FindMany(ctx, handle, Routes.Key([]int32{1, 2}), Routes.Key([]int32{1, 2})); err != nil || len(routes) != 1 {
		t.Fatal(routes, err)
	}
	if _, err := record.RelationOf(Profiles.Collection).Contains(ctx, nil, Profile{}); err == nil {
		t.Fatal("accepted a unique index as primary identity")
	}
	for _, table := range []string{"posts", "people", "comments"} {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+pgx.Identifier{dbSchema, table}.Sanitize()+" ADD COLUMN deployed_later text"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Posts.Create(ctx, handle, Posts.ID.Set(15), Posts.PersonID.Set(2)); err != nil {
		t.Fatal(err)
	}
	q := record.RelationOf(People.Collection).Preload(People.PostsByPerson.Order(Posts.ID.Desc()).Preload(Posts.Comments), People.Profile, People.Manager)
	people, err := q.Order(People.ID.Asc()).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if db.n != 5 || len(people) != 3 || len(people[0].PostsByPerson) != 2 || people[0].PostsByPerson[0].ID != 12 || len(people[0].PostsByPerson[1].Comments) != 2 || len(people[1].PostsByPerson) != 2 || people[2].PostsByPerson == nil || len(people[2].PostsByPerson) != 0 {
		t.Fatalf("nested loads in %d queries: %+v", db.n, people)
	}
	if people[0].Profile == nil || people[1].Profile != nil || people[0].Manager != nil || people[1].Manager.ID != 1 {
		t.Fatal("one-to-one or self-reference")
	}
	db.n = 0
	posts, err := record.RelationOf(Posts.Collection).Preload(Posts.Person, Posts.Editor).Order(Posts.ID.Asc()).All(ctx, db)
	if err != nil || db.n != 3 || posts[0].Person.ID != 1 || posts[1].Person.ID != 1 || posts[0].Editor.ID != 2 || posts[3].Person != nil {
		t.Fatalf("two roles %v, %d", err, db.n)
	}
	db.n = 0
	if err := record.Preload(ctx, db, posts[3:4], Posts.Person); err != nil || db.n != 0 {
		t.Fatal("null key", err, db.n)
	}
	if n, err := q.Count(ctx, db); err != nil || n != 3 || db.n != 1 {
		t.Fatal("count", n, db.n, err)
	}
	p, err := record.RelationOf(People.Collection).Preload(People.PostsByPerson.Where(Posts.ID.Eq(12))).Order(People.ID.Asc()).First(ctx, db)
	if err != nil || len(p.PostsByPerson) != 1 || p.PostsByPerson[0].ID != 12 {
		t.Fatal("scoped first", err, p)
	}
	if n, err := People.PostsByPerson.For(p).Count(ctx, db); err != nil || n != 2 {
		t.Fatal("association query", n, err)
	}
	db.n = 0
	owners := make([]Post, 8200)
	for i := range owners {
		owners[i] = posts[i%2]
	}
	if err := record.Preload(ctx, db, owners, Posts.Person); err != nil || db.n != 1 || owners[0].Person == nil || owners[0].Person != owners[8199].Person {
		t.Fatal("repeated owner", err, db.n)
	}
	db.n = 0
	large := make([]Person, 8200)
	for i := range large {
		large[i].ID = int64(i + 100)
	}
	large[8199].ID = 1
	if err := record.Preload(ctx, db, large, People.PostsByPerson); err != nil || db.n != 2 || len(large[8199].PostsByPerson) != 2 || len(large[7].PostsByPerson) != 0 {
		t.Fatal("batch boundary", err, db.n)
	}
	db.n, db.binds = 0, 0
	large[8191].ID = 1
	if err := record.Preload(ctx, db, large[:8192], People.PostsByPerson.Where(Posts.ID.Ne(11))); err != nil || db.n != 2 || db.binds != 8194 || len(large[8191].PostsByPerson) != 1 || large[8191].PostsByPerson[0].ID != 12 || large[8191].PostsByPerson[0].Person != &large[8191] {
		t.Fatal("scoped preload", err, db.n, db.binds)
	}
	profile, err := record.RelationOf(Profiles.Collection).Preload(Profiles.PersonAssociation).First(ctx, db)
	if err != nil || profile.PersonAssociation.ID != 1 || profile.Person != nil {
		t.Fatal("name collision", err)
	}
	db.n = 0
	edited, err := record.RelationOf(People.Collection).Preload(People.PostsByEditor).Where(People.ID.Eq(2)).First(ctx, db)
	if err != nil || len(edited.PostsByEditor) != 1 || edited.PostsByEditor[0].ID != 11 {
		t.Fatal("inverse role", err)
	}
	if n, err := Posts.Person.For(&posts[3]).Count(ctx, db); err != nil || n != 0 {
		t.Fatal("null owner", n, err)
	}
	db.n = 0
	players, err := record.RelationOf(Players.Collection).Preload(Players.Team).Order(Players.ID.Asc()).All(ctx, db)
	if err != nil || db.n != 2 || players[0].Team.ID != 1 || players[1].Team.ID != 2 || players[2].Team.ID != 3 || players[3].Team != nil {
		t.Fatal("composite", err, db.n)
	}
	badge, err := record.RelationOf(Teams.Collection).Preload(Teams.Badge).Where(Teams.ID.Eq(1)).First(ctx, db)
	if err != nil || badge.Badge == nil || badge.Badge.ID != 1 {
		t.Fatal("unique subset", err)
	}
	teams, err := record.RelationOf(Teams.Collection).Preload(Teams.Players).Order(Teams.ID.Asc()).Limit(2).All(ctx, db)
	if err != nil || len(teams) != 2 || len(teams[1].Players) != 1 || teams[1].Players[0].ID != 2 {
		t.Fatal("inverse", err, teams)
	}
	checkPreloadRevision(t, posts[0])
}

func TestThrough(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	db := &counted{DB: pg.Wrap(tx)}
	path := People.TeamsThroughMemberships
	people, err := record.RelationOf(People.Collection).Order(People.ID.Asc()).Preload(path.Order(Teams.ID.Desc())).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := people[0], people[1], people[2]
	got := a.TeamsThroughMemberships
	if db.n != 2 || len(got) != 3 || got[0].ID != 2 || got[1].ID != 1 || got[2].ID != 1 || len(b.TeamsThroughMemberships) != 1 || c.TeamsThroughMemberships == nil || len(c.TeamsThroughMemberships) != 0 {
		t.Fatalf("ordered duplicates and empty owners: %+v (%d)", people, db.n)
	}
	db.n = 0
	owners := []Person{a, b, a}
	if err := record.Preload(ctx, db, owners, path.Distinct().Preload(Teams.Players)); err != nil {
		t.Fatal(err)
	}
	if db.n != 2 || len(owners[0].TeamsThroughMemberships) != 2 || len(owners[1].TeamsThroughMemberships) != 1 || len(owners[2].TeamsThroughMemberships) != 2 || len(owners[2].TeamsThroughMemberships[0].Players) != 1 {
		t.Fatalf("distinct per owner: %+v (%d)", owners, db.n)
	}
	ranked := path.OrderThrough(Memberships.Active.Asc()).Order(Teams.ID.Desc())
	if n, err := ranked.Distinct().For(&a).Offset(1).Limit(2).Count(ctx, db); err != nil || n != 1 {
		t.Fatal("distinct teams after first", n, err)
	}
	ordered, err := ranked.For(&a).All(ctx, db)
	if err != nil || len(ordered) != 3 || ordered[0].ID != 1 || ordered[1].ID != 2 || ordered[2].ID != 1 {
		t.Fatal("through order", err, ordered)
	}
	scoped := path.WhereThrough(Memberships.Active.Eq(true)).Where(Teams.ID.Eq(1))
	joined, err := People.As("owners").Join(scoped.Join("active_teams")).Order(People.ID.Asc()).All(ctx, db)
	if err != nil || len(joined) != 2 || joined[0].ID != 1 || joined[1].ID != 2 {
		t.Fatal("scoped join", err, joined)
	}
	if n, err := People.Join(path.Distinct().Join("unique_teams")).Count(ctx, db); err != nil || n != 3 {
		t.Fatal("distinct join", err, n)
	}
	if n, err := scoped.For(&a).Count(ctx, db); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := path.For(&a).Count(ctx, db); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if err := record.Preload(ctx, db, owners, scoped); err != nil || len(owners[0].TeamsThroughMemberships) != 1 || owners[0].TeamsThroughMemberships[0].ID != 1 {
		t.Fatal("scoped batch", err)
	}
	teams, err := record.RelationOf(Teams.Collection).Order(Teams.ID.Asc()).Preload(Teams.PeopleThroughMemberships).All(ctx, db)
	if err != nil || len(teams[0].PeopleThroughMemberships) != 3 || len(teams[1].PeopleThroughMemberships) != 1 || len(teams[2].PeopleThroughMemberships) != 0 {
		t.Fatal("reverse composite", err, teams)
	}
	photos, err := People.PhotosThroughProfile.For(&a).Count(ctx, db)
	if err != nil || photos != 2 {
		t.Fatal("has one intermediate", photos, err)
	}
	comments, err := People.CommentsThroughPostsByPerson.For(&a).Order(Comments.ID.Desc()).Limit(2).All(ctx, db)
	if err != nil || len(comments) != 2 || comments[0].ID != 23 || comments[1].ID != 22 {
		t.Fatal("collection source", err, comments)
	}
	editors, err := People.EditorsThroughPostsByPerson.For(&a).Order(People.ID.Asc()).All(ctx, db)
	if err != nil || len(editors) != 2 || editors[0].ID != 2 || editors[1].ID != 3 {
		t.Fatal("self join", err, editors)
	}
}

func TestLinkWrites(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	handle := pg.Wrap(tx)
	p := People.TeamsThroughEnrollments
	owner, err := People.Find(ctx, handle, 1)
	if err != nil {
		t.Fatal(err)
	}
	team, err := Teams.Find(ctx, handle, 3)
	if err != nil {
		t.Fatal(err)
	}
	link, err := p.CreateLink(ctx, handle, owner, team, Enrollments.Active.Set(false))
	if err != nil || link.PersonID == nil || link.Org == nil || link.Code == nil || *link.PersonID != 1 || *link.Org != "b" || *link.Code != 1 || link.Active {
		t.Fatal(link, err)
	}
	if _, err := p.CreateLink(ctx, handle, owner, team, Enrollments.PersonID.Set(2)); err == nil {
		t.Fatal("overrode owner key")
	}
	if _, err := p.DeleteLinks(ctx, handle, owner, Team{}); err == nil {
		t.Fatal("accepted incomplete target")
	}
	original, err := Teams.Find(ctx, handle, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate code generated before the database lost its unique key.
	nested, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = nested.Exec(ctx, "ALTER TABLE "+pgx.Identifier{dbSchema, "enrollments"}.Sanitize()+" DROP CONSTRAINT enrollment_pair"); err != nil {
		t.Fatal(err)
	}
	if _, err = p.CreateLink(ctx, pg.Wrap(nested), owner, original); err != nil {
		t.Fatal(err)
	}
	var pgErr *pgconn.PgError
	if _, err = p.DeleteLinks(ctx, pg.Wrap(nested), owner, original); !errors.As(err, &pgErr) || pgErr.Code != "21000" {
		t.Fatalf("ambiguous link: %v", err)
	}
	if err = nested.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	n, err := p.DeleteLinks(ctx, handle, owner, original)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if count, err := p.For(&owner).Count(ctx, handle); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if count, err := Teams.PeopleThroughEnrollments.For(&original).Count(ctx, handle); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if count, err := Teams.Count(ctx, handle); err != nil || count != 3 {
		t.Fatal(count, err)
	}
}

func TestCompositeJoinKey(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	handle := pg.Wrap(tx)
	owner, err := People.Find(ctx, handle, 2)
	if err != nil {
		t.Fatal(err)
	}
	target, err := Teams.Find(ctx, handle, 3)
	if err != nil {
		t.Fatal(err)
	}
	// Org and code each repeat independently. A partial key must not match.
	if n, err := Players.Join(Players.Team.Join("team")).Count(ctx, handle); err != nil || n != 3 {
		t.Fatal("forward", n, err)
	}
	if n, err := Teams.Join(Teams.Players.Join("player")).Count(ctx, handle); err != nil || n != 3 {
		t.Fatal("reverse", n, err)
	}
	path := People.TeamsThroughRegistrations
	if _, err := path.CreateLink(ctx, handle, owner, target); err != nil {
		t.Fatal(err)
	}
	nested, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = path.CreateLink(ctx, pg.Wrap(nested), owner, target)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("duplicate link: %v", err)
	}
	if err := nested.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := Registrations.Find(ctx, handle, target.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := path.For(&owner).Count(ctx, handle); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := Teams.PeopleThroughRegistrations.DeleteLinks(ctx, handle, target, owner); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := Registrations.Find(ctx, handle, target.ID, owner.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestInverse(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	handle := pg.Wrap(tx)
	db := &counted{DB: handle}
	people, err := record.RelationOf(People.Collection).Order(People.ID.Asc()).Preload(People.PostsByPerson.Preload(Posts.Person, Posts.Comments), People.Profile, People.PostsByEditor).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if db.n != 5 || people[0].PostsByPerson[0].Person != &people[0] || people[1].PostsByEditor[0].Editor != &people[1] || people[1].PostsByEditor[0].Person != nil {
		t.Fatal("wrong owner or redundant inverse query", db.n)
	}
	if people[0].Profile.PersonAssociation != &people[0] {
		t.Fatal("one-to-one inverse")
	}
	for i := range people[0].PostsByPerson {
		post := &people[0].PostsByPerson[i]
		for j := range post.Comments {
			if post.Comments[j].Post != post {
				t.Fatal("nested inverse points to a copy")
			}
		}
	}
	profile, err := record.RelationOf(Profiles.Collection).Preload(Profiles.PersonAssociation).All(ctx, db)
	if err != nil || profile[0].PersonAssociation.Profile != &profile[0] {
		t.Fatal("reverse one-to-one", err)
	}
	scoped, err := record.RelationOf(People.Collection).Order(People.ID.Asc()).Preload(People.PostsByPerson.Preload(Posts.Person.Where(People.ID.Eq(99)))).All(ctx, db)
	if err != nil || scoped[0].PostsByPerson[0].Person != nil {
		t.Fatal("ignored explicit inverse scope", err)
	}
	owner, err := record.RelationOf(People.Collection).Preload(People.PostsByPerson.Preload(Posts.Person.Preload(People.Profile))).Order(People.ID.Asc()).First(ctx, db)
	if err != nil || owner.PostsByPerson[0].Person != owner || owner.Profile == nil {
		t.Fatal("single owner identity", err)
	}
	direct, err := People.PostsByPerson.For(owner).All(ctx, db)
	if err != nil || direct[0].Person != owner {
		t.Fatal("direct owner identity", err)
	}
	authors, err := record.RelationOf(Posts.Collection).Preload(Posts.Person).Order(Posts.ID.Asc()).All(ctx, db)
	if err != nil || authors[0].Person.PostsByPerson != nil {
		t.Fatal("partial collection marked loaded", err)
	}
	db.n, db.binds = 0, 0
	// A join can return the same owner twice. Rails attaches the inverse
	// to the first owner, then every duplicate sees the same nested path.
	owners := []Person{{ID: 1}, {ID: 1}}
	if err := record.Preload(ctx, db, owners, People.PostsByPerson.Preload(Posts.Person.Preload(People.Profile))); err != nil {
		t.Fatal(err)
	}
	if db.n != 2 || db.binds != 2 || owners[0].Profile == nil {
		t.Fatal("duplicate owner transfers", db.n, db.binds)
	}
	for i := range owners {
		if len(owners[i].PostsByPerson) != 2 {
			t.Fatal("missing posts", i)
		}
		for _, post := range owners[i].PostsByPerson {
			if post.Person != &owners[0] || post.Person.Profile.PersonAssociation != &owners[0] {
				t.Fatal("duplicate owner inverse", i)
			}
		}
	}
	db.n, db.binds = 0, 0
	again := Posts.Person.Preload(People.PostsByPerson.Preload(Posts.Comments))
	if err := record.Preload(ctx, db, owners, People.PostsByPerson.Order(Posts.ID.Asc()).Preload(again)); err != nil {
		t.Fatal(err)
	}
	if db.n != 2 || db.binds != 3 {
		t.Errorf("expected only posts and comments, got %d queries and %d binds", db.n, db.binds)
	}
	for i := range owners {
		if len(owners[i].PostsByPerson) != 2 {
			t.Fatal("missing repeated posts", i)
		}
		for j := range owners[i].PostsByPerson {
			post := &owners[i].PostsByPerson[j]
			if post.Person != &owners[0] || len(post.Comments) != 2-j || post.Comments[0].Post != post {
				t.Fatal("lost repeated inverse path", i, j)
			}
		}
	}
	for _, outer := range []record.Association[Person, Post]{People.PostsByPerson.Where(Posts.ID.Eq(11)), People.PostsByPerson.Order(Posts.ID.Desc())} {
		want, err := outer.For(&owners[0]).All(ctx, handle)
		if err != nil || len(want) == 0 {
			t.Fatal(want, err)
		}
		for _, inner := range []record.Preloader[Person]{People.PostsByPerson, outer} {
			db.n = 0
			if err := record.Preload(ctx, db, owners, outer.Preload(Posts.Person.Preload(inner))); err != nil {
				t.Fatal(err)
			}
			if db.n != 1 || len(owners[0].PostsByPerson) != len(want) || len(owners[1].PostsByPerson) != len(want) {
				t.Errorf("retraced posts: %d queries, want %d posts per person", db.n, len(want))
				continue
			}
			for i, row := range want {
				post := &owners[0].PostsByPerson[i]
				if post.ID != row.ID || post.Person != &owners[0] || post != &owners[1].PostsByPerson[i] {
					t.Fatalf("lost inverse for post %d", row.ID)
				}
			}
		}
		for _, inner := range []record.Preloader[Person]{People.PostsByPerson.Where(Posts.ID.Eq(12)), People.PostsByPerson.None(), People.PostsByPerson.Order(Posts.ID.Asc())} {
			db.n = 0
			first := &owners[0].PostsByPerson[0]
			err := record.Preload(ctx, db, owners, outer.Preload(Posts.Person.Preload(inner)))
			if err == nil || db.n != 1 || len(owners[0].PostsByPerson) == 0 || first != &owners[0].PostsByPerson[0] {
				t.Errorf("conflicting scope: %v, %d queries", err, db.n)
			}
		}
	}
	db.n, db.binds = 0, 0
	path := People.PostsByPerson
	if err := record.Preload(ctx, db, owners, path.Preload(Posts.Comments), People.Profile, path.Preload(Posts.Editor), path); err != nil {
		t.Fatal(err)
	}
	if db.n != 4 || len(owners[0].PostsByPerson) != 2 {
		t.Fatal("shared post path", db.n)
	}
	for _, post := range owners[0].PostsByPerson {
		if post.Editor == nil || len(post.Comments) == 0 || post.Person != &owners[0] {
			t.Fatal("missing post branch", post.ID)
		}
	}
	db.n, db.binds = 0, 0
	duplicates := make([]Post, 100)
	for i := range duplicates {
		duplicates[i] = authors[0]
	}
	if err := record.Preload(ctx, db, duplicates, Posts.Person.Preload(People.PostsByPerson)); err != nil {
		t.Fatal(err)
	}
	if db.n != 2 || db.binds != 2 || duplicates[0].Person != duplicates[99].Person || len(duplicates[0].Person.PostsByPerson) != 2 {
		t.Fatal("duplicate scalar transfers", db.n, db.binds)
	}
	db.n, db.binds = 0, 0
	copies := make([]Player, 5000)
	for i := range copies {
		org, code := "a", int32(1)
		copies[i] = Player{Org: &org, Code: &code}
	}
	if err := record.Preload(ctx, db, copies, Players.Team.Preload(Teams.Players)); err != nil {
		t.Fatal(err)
	}
	if db.n != 2 || db.binds != 4 || copies[0].Team != copies[len(copies)-1].Team || copies[0].Team.Players[0].Team != copies[0].Team {
		t.Fatal("composite key fanout", db.n)
	}
}

func TestTemporalKeys(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	a := Appointments
	at := time.Date(2024, 2, 29, 23, 0, 0, 0, time.UTC)
	east := time.FixedZone("east", 2*3600)
	clock := at.Add(-2 * time.Hour).In(east)
	instant := at.In(east)
	slots := []time.Time{instant}
	first := a.Key(at, at, at, []time.Time{at})
	for _, key := range []record.Key[Appointment]{
		a.Key(clock, at, at, []time.Time{at}),
		a.Key(at, instant, at, []time.Time{at}),
		a.Key(at, at, instant, []time.Time{at}),
		a.Key(at, at, at, slots),
		a.Key(at, at.Add(time.Nanosecond), at.Add(time.Nanosecond), slots),
	} {
		if rows, err := record.RelationOf(a.Collection).FindMany(ctx, pool, first, key); err != nil || len(rows) != 1 {
			t.Errorf("want one appointment for %v, got %d, %v", key, len(rows), err)
		}
	}
	// Each variant changes one stored component. Deduplicating any of
	// these with first would conceal a missing record.
	for _, missing := range []record.Key[Appointment]{
		a.Key(instant, at, at, slots),
		a.Key(at, clock, at, slots),
		a.Key(at, at, clock, slots),
		a.Key(at, at, at, []time.Time{clock}),
		a.Key(at, at.Add(time.Microsecond), at, slots),
	} {
		if _, err := record.RelationOf(a.Collection).FindMany(ctx, pool, first, missing); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("missing appointment for %v: %v", missing, err)
		}
	}
	err = pg.Wrap(conn).Transaction(ctx, func(tx record.Tx) error {
		_, err := a.Touch(ctx, tx, clock, instant, instant, slots, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if slots[0] != instant {
		t.Fatal("modified caller's array")
	}
	row, err := a.Find(ctx, pool, clock, instant, instant, slots)
	if err != nil || row.LockVersion != 1 || row.UpdatedAt == nil {
		t.Fatal(row, err)
	}

	// Change each representation without changing its stored endpoint.
	row.Days.Lower.Time = clock
	row.Windows[0].Lower.Time = instant
	row.Reservations[0].Lower.Time = instant
	if delta := a.Diff(row.revision, &row); delta.Any() {
		t.Fatal(delta.Names())
	}
	saved, err := a.Save(ctx, pool, row)
	if err != nil || saved.LockVersion != 1 || !saved.UpdatedAt.Equal(*row.UpdatedAt) {
		t.Fatal("equivalent endpoints wrote the row", saved, err)
	}
	// Swapping the same two inputs now changes all three SQL values.
	saved.Days.Lower.Time = instant
	saved.Windows[0].Lower.Time = clock
	saved.Reservations[0].Lower.Time = clock
	changed, err := a.Save(ctx, pool, saved)
	if err != nil || changed.LockVersion != 2 || changed.Days.Lower.Time.Day() != 1 ||
		!changed.Windows[0].Lower.Time.Equal(clock) || !changed.Reservations[0].Lower.Time.Equal(clock) {
		t.Fatal(changed, err)
	}
}

func TestFloatKeyPage(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	key := func(nan, value float64) record.Key[Sample] {
		return Samples.Key(float32(nan), nan, []float32{float32(nan), 0}, []float64{value, nan})
	}
	a := key(math.NaN(), 1)
	b := key(math.Float64frombits(0xfff8000000000002), 1)
	c := key(math.NaN(), 2)
	rows, err := record.RelationOf(Samples.Collection).Offset(1).Limit(1).FindMany(ctx, pool, a, b, c)
	if err != nil || len(rows) != 1 || rows[0].Ys[0] != 2 {
		t.Fatalf("duplicate displaced the next record: %+v, %v", rows, err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	db := &counted{DB: pg.Wrap(tx)}
	owners, err := record.RelationOf(Samples.Collection).FindMany(ctx, db, a, c)
	if err != nil || len(owners) != 2 {
		t.Fatal(owners, err)
	}
	owners = append(owners, owners[0])
	owners[2].Reading = math.Float64frombits(0xfff8000000000002)
	db.n, db.binds = 0, 0
	if err := record.Preload(ctx, db, owners, Samples.Observations); err != nil {
		t.Fatal(err)
	}
	if db.n != 1 || db.binds != 8 || len(owners[0].Observations) != 1 || len(owners[1].Observations) != 0 || len(owners[2].Observations) != 1 {
		t.Fatalf("preload: %d queries, %d bindings, owners %+v", db.n, db.binds, owners)
	}
}

func TestFloatKeyTouch(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	s := Samples
	nan := math.Float64frombits(0xfff8000000000002)
	xs, ys := []float32{float32(nan), 0}, []float64{1, nan}
	at := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	err = pg.Wrap(conn).Transaction(ctx, func(tx record.Tx) error {
		err := tx.Transaction(ctx, func(child record.Tx) error {
			rows, err := s.TouchWhere(ctx, child, s.Where(s.LockVersion.Eq(0)))
			if err == nil && len(rows) != 2 {
				t.Fatal(rows)
			}
			return err
		})
		if err != nil {
			return err
		}
		_, err = s.Touch(ctx, tx, float32(nan), nan, xs, ys, 1, record.TouchOptions[Sample]{Time: &at})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Find(ctx, pool, float32(nan), nan, xs, ys)
	if err != nil || row.LockVersion != 2 || row.UpdatedAt == nil || !row.UpdatedAt.Equal(at) {
		t.Fatal(row, err)
	}
	ys[0] = 2
	other, err := s.Find(ctx, pool, float32(nan), nan, xs, ys)
	if err != nil || other.LockVersion != 1 || other.UpdatedAt == nil || other.UpdatedAt.Equal(at) {
		t.Fatal(other, err)
	}
}

func TestNumericTouch(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	if err := RegisterTypes(ctx, conn); err != nil {
		t.Fatal(err)
	}
	r := Rates
	n := pgtype.Numeric{Int: big.NewInt(125), Exp: -2, Valid: true}
	stored, err := r.Find(ctx, pool, n)
	if err != nil || stored.Amount.Exp == n.Exp {
		t.Fatal("expected different stored scale", stored, err)
	}
	err = pg.Wrap(conn).Transaction(ctx, func(tx record.Tx) error {
		rows, err := r.TouchWhere(ctx, tx, r.Where(r.Amount.Eq(n)))
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].LockVersion != 1 {
			t.Fatal(rows)
		}
		if _, err := r.Touch(ctx, tx, stored.Amount, 1); err != nil {
			return err
		}
		if _, err := r.Touch(ctx, tx, n, 0); !errors.Is(err, record.ErrStale) {
			t.Fatal("stale version accepted", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Find(ctx, pool, n)
	if err != nil || got.LockVersion != 2 || got.UpdatedAt == nil {
		t.Fatal(got, err)
	}
}

func TestDecimalSave(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	if err := RegisterTypes(ctx, conn); err != nil {
		t.Fatal(err)
	}
	r := Rates
	key := pgtype.Numeric{Int: big.NewInt(126), Exp: -2, Valid: true}
	row, err := r.Find(ctx, pool, key)
	if err != nil {
		t.Fatal(err)
	}
	draft := r.New()
	if d := r.Diff(&draft, &row); d.Changed(r.Band) || d.Changed(r.Bands) || d.Changed(r.Tiers) || d.Changed(r.Plans) {
		t.Fatal("decimal range defaults", d.Names())
	}
	row.Spread = pgtype.Numeric{Int: big.NewInt(125), Exp: -2, Valid: true}
	row.Offers[0] = pgtype.Numeric{Int: big.NewInt(12500), Exp: -4, Valid: true}
	row.Band.Lower = row.Spread
	row.Bands[0].Lower = row.Spread
	row.Tiers[0].Upper = row.Spread
	row.Plans[0][0].Lower = row.Spread
	if d := r.Diff(row.revision, &row); d.Any() {
		t.Errorf("scale-only edits: %v", d.Names())
	}
	saved, err := r.Save(ctx, pool, row)
	if err != nil || saved.LockVersion != 0 || saved.UpdatedAt != nil || saved.Offers[0].Exp != -3 {
		t.Fatal("scale-only save wrote row", saved, err)
	}
	// Explicit assignment still allows changing display scale alone.
	saved, err = r.Update(ctx, pool, key, 0, r.Offers.Set(row.Offers))
	if err != nil || saved.LockVersion != 1 || saved.Offers[0].Exp != -4 {
		t.Fatal(saved, err)
	}
	row = saved
	row.Band.LowerType = pgtype.Exclusive
	row.Bands[0].Lower.Int.SetInt64(1260)
	row.Tiers[1].Upper.Int.SetInt64(5)
	row.Plans[0][0].Upper.Int.SetInt64(6)
	row.Spread.Int.SetInt64(1260)
	row.Offers[0].Int.SetInt64(12501)
	d := r.Diff(row.revision, &row)
	if !d.Changed(r.Spread) || !d.Changed(r.Offers) || !d.Changed(r.Band) || !d.Changed(r.Bands) || !d.Changed(r.Tiers) || !d.Changed(r.Plans) {
		t.Fatal(d.Names())
	}
	saved, err = r.Save(ctx, pool, row)
	if err != nil || saved.LockVersion != 2 || saved.Spread.Int.Int64() != 1260 || saved.Offers[0].Int.Int64() != 12501 {
		t.Fatal(saved, err)
	}
	if saved.Band.LowerType != pgtype.Exclusive || saved.Bands[0].Lower.Int.Int64() != 1260 || saved.Tiers[1].Upper.Int.Int64() != 5 || saved.Plans[0][0].Upper.Int.Int64() != 6 {
		t.Fatal(saved.Band, saved.Bands, saved.Tiers, saved.Plans)
	}
}

func TestRangeDefaults(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	q := Openings
	row := q.New()
	stored, err := q.Find(ctx, pool, 1)
	if err != nil {
		t.Fatal(err)
	}
	if row.Upcoming != nil || stored.Upcoming == nil {
		t.Fatal("computed range evaluated in draft")
	}
	var matches bool
	err = conn.QueryRow(ctx, `SELECT ROW(day,hours,available,seats,blocks,gaps,windows,fee)
		IS NOT DISTINCT FROM ROW($1,$2,$3,$4,$5,$6,$7,$8) FROM assoc.openings WHERE id=1`,
		row.Day, row.Hours, row.Available, row.Seats, row.Blocks, row.Gaps, row.Windows, row.Fee).Scan(&matches)
	if err != nil || !matches {
		t.Fatalf("database rejected draft defaults: %v", err)
	}
	stored.Upcoming = nil
	row.ID = stored.ID
	if d := q.Diff(&stored, &row); d.Any() {
		t.Fatalf("draft differs from database: %v", d.Names())
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	row.ID = 3
	row.Seats = nil
	row.Fee.Lower.Int.SetInt64(2)
	row.Windows[1] = row.Windows[0]
	fresh := q.New()
	if d := q.Diff(&stored, &fresh); d.Changed(q.Fee) || d.Changed(q.Windows) {
		t.Fatal("shared draft storage")
	}
	saved, err := q.Save(ctx, pg.Wrap(tx), row)
	if err != nil || saved.Seats != nil || saved.Upcoming == nil || saved.Fee.Lower.Int.Int64() != 2 || saved.Windows[1].LowerType != pgtype.Empty {
		t.Fatal(saved, err)
	}
}

type resultFormat struct {
	pgx.Tx
	format int16
}

func (db resultFormat) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return db.Tx.Query(ctx, sql, append([]any{pgx.QueryResultFormats{db.format}}, args...)...)
}

func TestNullableMultirange(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	handle := pg.Wrap(tx)
	q := Openings
	row := q.New()
	row.ID = 4
	type blocks = pgtype.Multirange[pgtype.Range[pgtype.Int8]]
	if len(row.Blocks) != 2 {
		t.Fatal("missing default", row.Blocks)
	}
	for i, want := range []blocks{nil, {}, q.New().Blocks, nil} {
		row.Blocks = want
		if !q.Diff(row.revision, &row).Changed(q.Blocks) {
			t.Fatal("missed edit", i)
		}
		row, err = q.Save(ctx, handle, row)
		if err != nil || !reflect.DeepEqual(row.Blocks, want) {
			t.Fatal("save", i, row.Blocks, err)
		}
		scope := q.Where(q.ID.Eq(row.ID))
		null, err := scope.Where(q.Blocks.IsNull()).Exists(ctx, handle)
		if err != nil || null != (want == nil) {
			t.Fatal("NULL", i, null, err)
		}
		for _, format := range []int16{pgx.TextFormatCode, pgx.BinaryFormatCode} {
			db := pg.Wrap(resultFormat{tx, format})
			got, err := q.Find(ctx, db, row.ID)
			if err != nil || !reflect.DeepEqual(got.Blocks, want) {
				t.Fatal("find", i, format, got.Blocks, err)
			}
			values, err := record.Pluck(ctx, db, q.Blocks.SelectFrom(scope))
			if err != nil || len(values) != 1 || !reflect.DeepEqual(values[0], want) {
				t.Fatal("pluck", i, format, values, err)
			}
			if len(got.Blocks) > 0 {
				got.Blocks[0].Upper.Int64++
				if !q.Diff(got.revision, &got).Changed(q.Blocks) {
					t.Fatal("revision aliases scanned multirange")
				}
			}
		}
	}
}

func TestRangeQueries(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	q := Openings
	start := time.Date(2024, 2, 29, 23, 0, 0, 0, time.UTC)
	east := time.FixedZone("east", 2*3600)
	local := start.Add(-2 * time.Hour).In(east)
	instant := start.In(east)
	match := func(id int32, scope record.Collection[Opening]) {
		t.Helper()
		row, err := scope.Sole(ctx, pool)
		if err != nil || row.ID != id {
			t.Fatal(row, err)
		}
	}
	match(1, q.Where(q.Day.Contains(local), q.Day.Lower().Eq(local),
		q.Hours.Contains(instant), q.Hours.Lower().Eq(instant),
		q.Available.Contains(instant), q.Available.Lower().Eq(instant),
		q.Available.Upper().Eq(start.Add(3*time.Hour))))
	match(2, q.Where(q.Available.Lower().IsNull(), q.Available.Upper().IsNull()))

	window := func(hour int) pgtype.Multirange[pgtype.Range[pgtype.Timestamptz]] {
		from := start.Add(time.Duration(hour) * time.Hour)
		return pgtype.Multirange[pgtype.Range[pgtype.Timestamptz]]{{
			Lower: pgtype.Timestamptz{Time: from, Valid: true}, LowerType: pgtype.Inclusive,
			Upper: pgtype.Timestamptz{Time: from.Add(time.Hour), Valid: true}, UpperType: pgtype.Exclusive, Valid: true,
		}}
	}
	first, gap, last := window(0), window(1), window(2)
	match(1, q.Where(q.Available.ContainsRange(first), q.Available.Overlaps(last),
		q.Available.ContainedBy(append(first, last...)), q.Available.Adjacent(window(3))))
	if ok, err := q.Where(q.Available.Contains(start.Add(time.Hour)).Or(q.Available.Overlaps(gap)).Or(q.Available.Adjacent(gap))).Exists(ctx, pool); err != nil || ok {
		t.Fatal("gap matched", ok, err)
	}
}

func TestIntervalKeyTouch(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	days := pgtype.Interval{Days: 30, Valid: true}
	breaks := []pgtype.Interval{{Days: -1, Microseconds: 86400000000 - 1, Valid: true}}
	err = pg.Wrap(conn).Transaction(ctx, func(tx record.Tx) error {
		err := tx.Transaction(ctx, func(child record.Tx) error {
			rows, err := Terms.TouchWhere(ctx, child, Terms.Where(Terms.Duration.Eq(days)))
			if err == nil && len(rows) != 1 {
				t.Fatal(rows)
			}
			return err
		})
		if err != nil {
			return err
		}
		_, err = Terms.Touch(ctx, tx, days, breaks, 1)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := Terms.Find(ctx, pool, days, breaks)
	if err != nil || row.LockVersion != 2 || row.Duration.Months != 1 || row.Breaks[0].Microseconds != -1 {
		t.Fatal(row, err)
	}
	// Calendar arithmetic distinguishes a month from 30 days even though
	// a unique index considers them the same key.
	row.Renewed = days
	saved, err := Terms.Save(ctx, pool, row)
	if err != nil || saved.LockVersion != 3 || saved.Renewed != days {
		t.Fatal(saved, err)
	}
}

func TestPhotoTableCopy(t *testing.T) {
	query := func() (string, []any, error) {
		return record.RelationOf(Photos.Collection).Where(Photos.OriginalColumn.Eq([]byte("large"))).Order(Photos.ID.Desc()).Limit(1).SQL()
	}
	before, args, err := query()
	if err != nil {
		t.Fatal(err)
	}
	local := Photos
	local.OriginalColumn = local.Preview
	local.Collection = local.None()
	localSQL, _, err := local.SQL()
	if err != nil || local.OriginalColumn == Photos.OriginalColumn || !strings.Contains(localSQL, "WHERE FALSE") {
		t.Fatal("expected changes on the local table only")
	}
	after, params, err := query()
	if err != nil || before != after || !reflect.DeepEqual(args, params) {
		t.Fatal(before, args, after, params, err)
	}
}

func TestPhotoOriginal(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool := pg.Wrap(conn)
	photo, err := record.RelationOf(Photos.Collection).Preload(Photos.Profile).Order(Photos.ID.Asc()).First(ctx, pool)
	if err != nil || photo.Profile == nil || photo.Preview == nil {
		t.Fatal("expected a photo with profile and preview", err)
	}
	photo.Original[0] = 'L'
	before, ok := Photos.Original(*photo)
	if !ok || before.Profile != nil || before.revision != nil || string(before.Original) != "large" || before.Preview == nil || string(*before.Preview) != "small" {
		t.Fatal("expected an independent baseline without preloads")
	}
	before.Original[0] = 'L'
	(*before.Preview)[0] = 'S'
	diff := Photos.Changes(*photo)
	if !diff.Changed(Photos.OriginalColumn) || diff.Changed(Photos.Preview) || string(*photo.Preview) != "small" {
		t.Fatal("mutating the returned original changed the row or its revision", diff.Names())
	}
}
