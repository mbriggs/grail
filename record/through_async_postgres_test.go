//go:build !grail_sqlite

package record_test

import (
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

func TestPostgresAsyncThrough(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations())
	r := postgresDestruction(t, db, "post.tags")
	checkThrough(t, r)
	for _, commit := range []bool{false, true} {
		t.Run(map[bool]string{true: "commit", false: "rollback"}[commit], func(t *testing.T) {
			prepareThrough(t, r, "shared")
			r.blockedCleanup(t, db, moveTag, commit, func(tx destructionTx, b destruction) (bool, error) {
				return tx.removeTags(b, true, false)
			})
			scenario := "shared"
			if commit {
				scenario = "move"
			}
			got := throughTrace{Partial: [][2]int{}}
			checkThroughState(t, r, got, throughCases(true)[scenario])
		})
	}
}
