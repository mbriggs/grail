package sqlitejob

import (
	"database/sql"
	"errors"
	"testing"
)

func TestClaimPriority(t *testing.T) {
	t.Parallel()
	for _, ahead := range []int{0, 127, 128, 20000} {
		db, other := backlog(t, ahead, 6)
		ctx := t.Context()
		if _, err := db.ExecContext(ctx, `UPDATE grail_jobs_pending SET priority=CASE id-?1
 WHEN 1 THEN 2147483647 WHEN 2 THEN -2 WHEN 3 THEN 0 WHEN 4 THEN -2
 WHEN 5 THEN -2147483648 WHEN 6 THEN 0 ELSE -2147483648 END`, ahead); err != nil {
			t.Fatal(err)
		}
		for _, offset := range []int{5, 2, 4, 3, 6, 1} {
			c, err := takeLease(ctx, db, "labels")
			if err != nil || c.ID != int64(ahead+offset) {
				t.Fatalf("future prefix %d: got %d want %d: %v", ahead, c.ID, ahead+offset, err)
			}
			db, other = other, db
		}
		if _, err := takeLease(ctx, db, "labels"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	}
}
