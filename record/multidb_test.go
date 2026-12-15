package record_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

// Two independent databases can both have the same primary key. A
// callback fires once only when both writes commit.
type commitOutcome struct {
	Primary, Audit, Notifications int
}

func checkCommitOutcomes(t *testing.T, got []commitOutcome) {
	t.Helper()
	want := []commitOutcome{{1, 1, 1}, {0, 1, 0}, {1, 0, 0}, {0, 0, 0}}
	if !slices.Equal(got, want) {
		t.Fatalf("commit outcomes %+v, want %+v", got, want)
	}
}

func TestDatabaseCommitOutcomes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	primary, audit := testdb.Postgres(t), testdb.Postgres(t)
	for _, db := range []record.DB{primary, audit} {
		if _, err := db.Exec(ctx, "CREATE TABLE events (id bigint PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
	}
	abort := errors.New("cancel")
	var outcomes []commitOutcome
	for mask := range 4 {
		var outcome commitOutcome
		err := record.TransactionFunc(ctx, primary, func(outer pgx.Tx) error {
			if _, err := outer.Exec(ctx, "INSERT INTO events VALUES ($1)", mask); err != nil {
				return err
			}
			err := record.TransactionFunc(ctx, audit, func(inner pgx.Tx) error {
				if _, err := inner.Exec(ctx, "INSERT INTO events VALUES ($1)", mask); err != nil {
					return err
				}
				if err := record.AfterAllTransactionsCommit(func() { outcome.Notifications++ }, record.Callbacks(outer), record.Callbacks(inner)); err != nil {
					return err
				}
				if mask&2 != 0 {
					return abort
				}
				return nil
			})
			if outcome.Notifications != 0 {
				t.Error("notified before outer commit")
			}
			if mask&2 != 0 && errors.Is(err, abort) {
				err = nil
			}
			if err != nil {
				return err
			}
			if mask&1 != 0 {
				return abort
			}
			return nil
		})
		if mask&1 != 0 && !errors.Is(err, abort) || mask&1 == 0 && err != nil {
			t.Fatal(mask, err)
		}
		for db, dst := range map[record.DB]*int{primary: &outcome.Primary, audit: &outcome.Audit} {
			if err := db.QueryRow(ctx, "SELECT count(*) FROM events WHERE id=$1", mask).Scan(dst); err != nil {
				t.Fatal(err)
			}
		}
		outcomes = append(outcomes, outcome)
	}
	checkCommitOutcomes(t, outcomes)
}

func TestRailsDatabaseCommitOutcomes(t *testing.T) {
	testcases.Reference(t, "GRAIL_RAILS_ROOT")
	audit := testdb.Postgres(t)
	_, out := railsComparison(t, `
class Audit < ActiveRecord::Base
  self.abstract_class = true
end
options = PG::Connection.conninfo_parse(ENV.fetch("GRAIL_AUDIT_URL")).to_h { |o| [o[:keyword].to_sym, o[:val]] }.compact
Audit.establish_connection(options.merge(adapter: "postgresql"))
primary = ActiveRecord::Base.connection
audit = Audit.connection
[primary, audit].each { |db| db.execute("CREATE TABLE events(id bigint PRIMARY KEY)") }
print JSON.generate(4.times.map do |mask|
  calls = 0
  ActiveRecord::Base.transaction do
    primary.execute("INSERT INTO events VALUES (#{mask})")
    Audit.transaction do
      audit.execute("INSERT INTO events VALUES (#{mask})")
      ActiveRecord.after_all_transactions_commit { calls += 1 }
      raise ActiveRecord::Rollback if mask[1] == 1
    end
    raise "early notification" unless calls.zero?
    raise ActiveRecord::Rollback if mask[0] == 1
  end
  count = "SELECT count(*) FROM events WHERE id=#{mask}"
  { Primary: primary.select_value(count), Audit: audit.select_value(count), Notifications: calls }
end)
`, "GRAIL_AUDIT_URL="+audit.Config().ConnString())
	var results []commitOutcome
	if err := json.Unmarshal(out, &results); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	checkCommitOutcomes(t, results)
}
