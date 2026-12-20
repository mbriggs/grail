//go:build !grail_sqlite

package record_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

func TestPostgresAsyncSingular(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations())
	r := postgresDestruction(t, db, "story.targets")
	checkSingular(t, r)
	t.Run("recreate-during-cleanup", func(t *testing.T) {
		ctx := t.Context()
		checkCleanupFirst(t, r, func() error {
			var acquired bool
			if err := db.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(7401, 1)").Scan(&acquired); err != nil {
				return err
			}
			if acquired {
				return errors.New("cleanup did not exclude recreation")
			}
			return nil
		})
	})
	for _, commit := range []bool{true, false} {
		t.Run(map[bool]string{true: "recreate-commit", false: "recreate-rollback"}[commit], func(t *testing.T) {
			retireCoveredStory(t, r)
			const restore = "SELECT pg_advisory_xact_lock(7401, 1); INSERT INTO stories(id) VALUES(1)"
			r.blockedCleanup(t, db, restore, commit, destructionTx.removeStoryTarget)
			scenario := "cover"
			if commit {
				scenario = "recreate"
			}
			if got := readSingular(t, r); !reflect.DeepEqual(got, singularCases(false)[scenario].Remaining) {
				t.Fatal("after recreation", got)
			}
		})
		t.Run(map[bool]string{true: "adoption-commit", false: "adoption-rollback"}[commit], func(t *testing.T) {
			if err := r.begin(func(tx destructionTx) error {
				if err := tx.exec(resetSingular + singularChanges["author"][0]); err != nil {
					return err
				}
				return tx.removeStory(1)
			}); err != nil {
				t.Fatal(err)
			}
			const claim = "UPDATE stories SET writer_id=7,writer_type='Author' WHERE id=2 AND EXISTS (SELECT 1 FROM authors WHERE id=7 FOR KEY SHARE)"
			r.blockedCleanup(t, db, claim, commit, destructionTx.removeStoryTarget)
			scenario := "author"
			if commit {
				scenario = "adopt"
			}
			if got := readSingular(t, r); !reflect.DeepEqual(got, singularCases(false)[scenario].Remaining) {
				t.Fatal("after adoption", got)
			}
		})
	}
}
