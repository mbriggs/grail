//go:build !grail_sqlite

package sqlitejob

import (
	"testing"

	"github.com/mbriggs/grail/job"
)

func TestRejectMixedSupervisors(t *testing.T) {
	db, _ := openQueue(t)
	s := job.Supervisor{}
	if s.Check(Scheduler{}.Process("clock")) == nil {
		t.Fatal("PostgreSQL accepted SQLite scheduler")
	}
	for _, child := range []job.Process{job.Scheduler{}.Process("clock"), job.Dispatcher{}.Process("dispatch")} {
		err := s.CheckSQLite(child)
		if err == nil {
			t.Fatal("SQLite accepted PostgreSQL service")
		}
		if actual := s.RunSQLite(t.Context(), db, child); actual == nil || err.Error() != actual.Error() {
			t.Fatal(err, actual)
		}
	}
}
