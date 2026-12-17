package domain

import (
	"database/sql"
	"errors"
	"slices"
	"testing"
)

func TestRecentSearches(t *testing.T) {
	db, _ := presenceDB(t)
	ctx := t.Context()
	record := func(user int64, q string) {
		t.Helper()
		if err := RecordSearch(ctx, db, user, SearchQuery(q)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(user int64, want ...string) {
		t.Helper()
		rows, err := RecentSearches(ctx, db, user)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range rows {
			got = append(got, row.Query)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("user %d history %q, want %q", user, got, want)
		}
	}
	record(1, "one")
	record(1, "café—東京_2!")
	record(1, "!?!")
	check(1, "café 東京_2 ", "one")
	for _, q := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "one", "eleven", "eleven"} {
		record(2, q)
	}
	check(2, "eleven", "one", "ten", "nine", "eight", "seven", "six", "five", "four", "three")
	if err := ClearSearches(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	check(1)
	record(1, "mine")
	if _, err := db.Exec(`CREATE TRIGGER reject_deactivation BEFORE UPDATE OF status ON users
 BEGIN SELECT RAISE(ABORT,'try again'); END`); err != nil {
		t.Fatal(err)
	}
	if err := Deactivate(ctx, db, 1, 2); err == nil {
		t.Fatal("expected rollback")
	}
	check(2, "eleven", "one", "ten", "nine", "eight", "seven", "six", "five", "four", "three")
	if _, err := db.Exec("DROP TRIGGER reject_deactivation"); err != nil {
		t.Fatal(err)
	}
	if err := Deactivate(ctx, db, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := RecordSearch(ctx, db, 2, "late"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	check(2)
	check(1, "mine")
}
