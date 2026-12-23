package sqlitejob

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestRejectMixedSupervisors(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	s := job.Supervisor{}
	clock := Scheduler{}.Process("local")
	mustOK(t, s.Check(clock))
	for _, child := range []job.Process{job.Scheduler{}.Process("clock"), job.Dispatcher{}.Process("dispatch")} {
		if err := s.Check(child, clock); !errors.Is(err, record.ErrDialectMismatch) {
			t.Fatal("accepted mixed group", err)
		}
		if err := s.Run(t.Context(), sqlite.Wrap(db), child); !errors.Is(err, record.ErrDialectMismatch) {
			t.Fatal("accepted PostgreSQL service on SQLite", err)
		}
	}
}
