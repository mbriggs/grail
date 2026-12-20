package arel_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func TestLockTargets(t *testing.T) {
	base := arel.From[item]("public", "items")
	const alias = `peer"row`
	joined := base.As("left").Join(arel.JoinOnAs[item](base, alias))
	more := []string{alias}
	both := joined.ForUpdate().LockOf("left", more...).SkipLocked()
	more[0] = "unknown"
	for _, tc := range []struct {
		suffix string
		q      arel.Select[item]
	}{
		{q: both, suffix: ` FOR UPDATE OF "left", "peer""row" SKIP LOCKED`},
		{q: both.LockOf(alias).NoWait(), suffix: ` FOR UPDATE OF "peer""row" NOWAIT`},
		{q: joined.ForShare().LockOf("left"), suffix: ` FOR SHARE OF "left"`},
		{q: joined.ForNoKeyUpdate().LockOf(alias), suffix: ` FOR NO KEY UPDATE OF "peer""row"`},
		{q: base.ForKeyShare().LockOf("items"), suffix: ` FOR KEY SHARE OF "items"`},
		{q: joined.ForUpdate(), suffix: " FOR UPDATE"},
	} {
		sql, _, err := tc.q.Build()
		if err != nil || !strings.HasSuffix(sql, tc.suffix) {
			t.Fatal(sql, err, tc.suffix)
		}
		if sql, _, err := tc.q.BuildFor(arel.SQLite); err == nil || sql != "" {
			t.Fatal("SQLite lock", sql, err)
		}
	}
	for _, bad := range []arel.Select[item]{
		joined.ForUpdate().LockOf("items"), joined.ForShare().LockOf("left", "unknown"),
		base.ForUpdate().LockOf(""), base.ForUpdate().LockOf("items").As("changed"),
		arel.Derived(joined, "outer").ForUpdate().LockOf(alias),
	} {
		if sql, _, err := bad.Build(); err == nil || sql != "" {
			t.Fatal("invalid lock target", sql, err)
		}
	}
	target, err := both.BatchTarget(false)
	must(t, err)
	sql, _, err := target.ForUpdate().Build()
	if err != nil || !strings.HasSuffix(sql, " FOR UPDATE") {
		t.Fatal("stale batch target", sql, err)
	}
	defer func() {
		if recover() == nil {
			t.Error("accepted targets without lock strength")
		}
	}()
	base.LockOf("items")
}

func TestOuterJoinLock(t *testing.T) {
	db, _, q := fixture(t)
	right := arel.JoinOnAs[item](q, "missing", arel.Ref[item]("missing", id).Eq(99)).Left()
	joined := q.Join(right).ForUpdate()
	ids(t, db, joined.LockOf("items"), 1, 2, 3)
	// PostgreSQL requires a subquery after LATERAL even for a bare table.
	ids(t, db, q.Join(right.Lateral()).ForUpdate().LockOf("items"), 1, 2, 3)
	for _, bad := range []arel.Select[item]{joined, joined.LockOf("missing")} {
		_, err := record.Pluck(t.Context(), db, id.SelectFrom(bad))
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "0A000" {
			t.Fatal("expected nullable-side rejection", err)
		}
	}
}

func TestArrayFrom(t *testing.T) {
	db, _, q := fixture(t)
	for _, want := range [][]int32{{2, 1}, {}} {
		sub := q.Where(group.Eq(10)).Order(id.Desc())
		if len(want) == 0 {
			sub = sub.Limit(0)
		}
		ids := arel.ArrayFrom[item](id.SelectFrom(sub))
		projection := ids.SelectFrom(q.Where(id.Eq(3)))
		got, err := record.Pick(t.Context(), db, projection)
		must(t, err)
		if got == nil || !slices.Equal(got, want) {
			t.Fatal(got)
		}
		if _, _, err := projection.BuildFor(arel.SQLite); err == nil {
			t.Fatal("SQLite accepted ARRAY")
		}
	}
}
