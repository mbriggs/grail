package record_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

const singularSchema = `
CREATE TABLE stories(id integer PRIMARY KEY, writer_id integer, writer_type text CHECK (writer_type IN ('Author','Studio')));
CREATE TABLE covers(id integer PRIMARY KEY, story_id integer NOT NULL UNIQUE, identity_key integer UNIQUE NOT NULL);
CREATE TABLE authors(id integer PRIMARY KEY, identity_key integer UNIQUE NOT NULL);
CREATE TABLE studios(id integer PRIMARY KEY, identity_key integer UNIQUE NOT NULL);`

const resetSingular = `
DELETE FROM stories; DELETE FROM covers; DELETE FROM authors; DELETE FROM studios;
INSERT INTO stories(id) VALUES(1),(2);
INSERT INTO authors VALUES(7,70);
INSERT INTO studios VALUES(7,70);`

const addCover = "INSERT INTO covers VALUES(7,1,70)"
const moveCover = "UPDATE covers SET story_id=2 WHERE id=7"

const replaceCover = "DELETE FROM covers; INSERT INTO covers VALUES(7,1,71)"

var singularChanges = map[string][2]string{
	"reuse":        {addCover, replaceCover},
	"retry-reuse":  {addCover, ""},
	"reuse-author": {"UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=1", "DELETE FROM authors; INSERT INTO authors VALUES(7,71)"},
	"reuse-studio": {"UPDATE stories SET writer_type='Studio',writer_id=7 WHERE id=1", "DELETE FROM studios; INSERT INTO studios VALUES(7,71)"},
	"cover":        {addCover, ""},
	"rollback":     {addCover, ""},
	"recreate":     {addCover, "INSERT INTO stories(id) VALUES(1)"},
	"move":         {addCover, moveCover},
	"late":         {addCover, "DELETE FROM covers; INSERT INTO covers VALUES(8,1,80)"},
	"retry":        {addCover, ""},
	"retry-move":   {addCover, ""},
	"author":       {"UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=1", ""},
	"studio":       {"UPDATE stories SET writer_type='Studio',writer_id=7 WHERE id=1", ""},
	"adopt":        {"UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=1", "UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=2"},
	"collision":    {"UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=1", "UPDATE stories SET writer_type='Studio',writer_id=7 WHERE id=2"},
	"replace":      {"UPDATE stories SET writer_type='Studio',writer_id=7 WHERE id=1", "INSERT INTO stories VALUES(1,7,'Author')"},
	"missing":      {"UPDATE stories SET writer_type='Author',writer_id=8 WHERE id=1", "INSERT INTO authors VALUES(8,80)"},
}

type singularTrace struct {
	Target             string
	Partial, Remaining [][]int // stories, covers, authors, studios
	Blocked            bool
}

func singularCases(rails bool) map[string]singularTrace {
	gone := [][]int{{2}, {}, {7}, {7}}
	kept := [][]int{{2}, {7}, {7}, {7}}
	author := [][]int{{2}, {}, {}, {7}}
	moved, adopted, replacedStudio := kept, gone, gone
	if rails {
		moved, adopted, replacedStudio = gone, author, [][]int{{2}, {}, {7}, {}}
	}
	return map[string]singularTrace{
		"reuse":        {Target: "Cover", Blocked: false, Partial: [][]int{}, Remaining: moved},
		"retry-reuse":  {Target: "Cover", Blocked: false, Partial: kept, Remaining: moved},
		"reuse-author": {Target: "Author", Blocked: false, Partial: [][]int{}, Remaining: adopted},
		"reuse-studio": {Target: "Studio", Blocked: false, Partial: [][]int{}, Remaining: replacedStudio},
		"cover":        {Target: "Cover", Blocked: false, Partial: [][]int{}, Remaining: gone},
		"rollback":     {Target: "", Blocked: false, Partial: [][]int{}, Remaining: [][]int{{1, 2}, {7}, {7}, {7}}},
		"recreate":     {Target: "Cover", Blocked: true, Partial: [][]int{}, Remaining: [][]int{{1, 2}, {7}, {7}, {7}}},
		"move":         {Target: "Cover", Blocked: false, Partial: [][]int{}, Remaining: moved},
		"late":         {Target: "Cover", Blocked: false, Partial: [][]int{}, Remaining: [][]int{{2}, {8}, {7}, {7}}},
		"retry":        {Target: "Cover", Blocked: false, Partial: kept, Remaining: gone},
		"retry-move":   {Target: "Cover", Blocked: false, Partial: kept, Remaining: moved},
		"author":       {Target: "Author", Blocked: false, Partial: [][]int{}, Remaining: author},
		"studio":       {Target: "Studio", Blocked: false, Partial: [][]int{}, Remaining: [][]int{{2}, {}, {7}, {}}},
		"adopt":        {Target: "Author", Blocked: false, Partial: [][]int{}, Remaining: adopted},
		"collision":    {Target: "Author", Blocked: false, Partial: [][]int{}, Remaining: author},
		"replace":      {Target: "Studio", Blocked: true, Partial: [][]int{}, Remaining: [][]int{{1, 2}, {}, {7}, {7}}},
		"missing":      {Target: "", Blocked: false, Partial: [][]int{}, Remaining: [][]int{{2}, {}, {7, 8}, {7}}},
	}
}

func TestRailsAsyncSingular(t *testing.T) {
	script, err := os.ReadFile("testdata/destroy_singular.rb")
	if err != nil {
		t.Fatal(err)
	}
	cases, err := json.Marshal(singularChanges)
	if err != nil {
		t.Fatal(err)
	}
	_, data := railsComparison(t, string(script), "RUBYLIB="+os.Getenv("GRAIL_RAILS_ROOT")+"/activejob/lib", "SCHEMA="+singularSchema, "RESET="+resetSingular, "REPLACE_COVER="+replaceCover, "CASES="+string(cases))
	var got map[string]singularTrace
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("%v %s", err, data)
	}
	expected := singularCases(true)
	expected["overlap"] = singularTrace{Target: "Cover", Blocked: false, Partial: [][]int{}, Remaining: [][]int{{1, 2}, {}, {7}, {7}}}
	if len(got) != len(expected) {
		t.Fatal("unexpected Rails histories", len(got))
	}
	for name, want := range expected {
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s got %+v want %+v", name, got[name], want)
		}
	}
}

// A story owns its cover and retires its writer only if no other story
// claims that writer. Each table assigns identity keys that never repeat,
// even if an application reuses an ID. Story references use ordinary IDs.
var singularTargets = []struct{ name, capture, lock, remove string }{
	{"Cover", "SELECT identity_key FROM covers WHERE story_id=$1", "", "DELETE FROM covers WHERE identity_key=$1 AND story_id=$2"},
	{"Author", "SELECT a.identity_key FROM authors a JOIN stories s ON s.writer_id=a.id WHERE s.id=$1 AND s.writer_type='Author'",
		"SELECT id FROM authors WHERE identity_key=$1 FOR UPDATE",
		"DELETE FROM authors WHERE identity_key=$1 AND NOT EXISTS (SELECT 1 FROM stories WHERE writer_type='Author' AND writer_id=authors.id)"},
	{"Studio", "SELECT a.identity_key FROM studios a JOIN stories s ON s.writer_id=a.id WHERE s.id=$1 AND s.writer_type='Studio'",
		"SELECT id FROM studios WHERE identity_key=$1 FOR UPDATE",
		"DELETE FROM studios WHERE identity_key=$1 AND NOT EXISTS (SELECT 1 FROM stories WHERE writer_type='Studio' AND writer_id=studios.id)"},
}

func (tx destructionTx) removeStory(owner int) error {
	rows, err := tx.ids("SELECT id FROM stories WHERE id=$1"+tx.forUpdate, owner)
	if err != nil || len(rows) == 0 {
		return err
	}
	for _, target := range singularTargets {
		ids, err := tx.ids(target.capture, owner)
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			if err := tx.enqueue(destruction{Target: target.name, Owner: owner, IDs: ids}); err != nil {
				return err
			}
		}
	}
	return tx.exec("DELETE FROM stories WHERE id=$1", owner)
}

func (tx destructionTx) removeStoryTarget(b destruction) (bool, error) {
	if len(b.IDs) != 1 {
		return false, errors.New("invalid singular key")
	}
	// An absent story has no row to lock. Recreation takes this same
	// transaction lock before inserting. Read the owner after the wait.
	if tx.forUpdate != "" {
		if err := tx.exec("SELECT pg_advisory_xact_lock(7401, $1)", b.Owner); err != nil {
			return false, err
		}
	}
	live, err := tx.ids("SELECT id FROM stories WHERE id=$1", b.Owner)
	if err != nil || len(live) > 0 {
		return len(live) > 0, err
	}
	for _, target := range singularTargets {
		if target.name != b.Target {
			continue
		}
		if b.Target == "Cover" {
			return false, tx.exec(target.remove, b.IDs[0], b.Owner)
		}
		// Claims hold FOR KEY SHARE. Check references in a fresh Read
		// Committed snapshot after waiting for those writers to finish.
		if tx.forUpdate != "" {
			if _, err := tx.ids(target.lock, b.IDs[0]); err != nil {
				return false, err
			}
		}
		return false, tx.exec(target.remove, b.IDs[0])
	}
	return false, errors.New("unknown story target")
}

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

func retireCoveredStory(t *testing.T, r destructionRun) {
	t.Helper()
	if err := r.begin(func(tx destructionTx) error {
		if err := tx.exec(resetSingular + addCover); err != nil {
			return err
		}
		return tx.removeStory(1)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteAsyncSingular(t *testing.T) {
	r := sqliteDestruction(t, "story.targets")
	checkSingular(t, r)
	t.Run("recreate-during-cleanup", func(t *testing.T) {
		r.sqlite.SetMaxOpenConns(2)
		checkCleanupFirst(t, r, func() error {
			_, err := r.sqlite.ExecContext(t.Context(), "INSERT INTO stories(id) VALUES(1)")
			var busy interface{ Code() int }
			if !errors.As(err, &busy) || busy.Code() != 5 {
				return errors.Join(errors.New("expected SQLITE_BUSY"), err)
			}
			return nil
		})
	})
}

// Try to recreate the story after the worker has deleted the cover but
// before its transaction acknowledges the job and commits.
func checkCleanupFirst(t *testing.T, r destructionRun, tryRestore func() error) {
	t.Helper()
	retireCoveredStory(t, r)
	worked, err := r.poll(func(tx destructionTx, _ int64, b destruction) error {
		blocked, err := tx.removeStoryTarget(b)
		if err != nil || blocked {
			return errors.Join(fmt.Errorf("cleanup blocked=%v", blocked), err)
		}
		return tryRestore()
	})
	if err != nil || !worked {
		t.Fatal(worked, err)
	}
	if err := r.begin(func(tx destructionTx) error {
		if tx.forUpdate != "" {
			if err := tx.exec("SELECT pg_advisory_xact_lock(7401, 1)"); err != nil {
				return err
			}
		}
		return tx.exec("INSERT INTO stories(id) VALUES(1)")
	}); err != nil {
		t.Fatal(err)
	}
	if got := readSingular(t, r); !reflect.DeepEqual(got, [][]int{{1, 2}, {}, {7}, {7}}) {
		t.Fatal(got)
	}
}

func readSingular(t *testing.T, r destructionRun) [][]int {
	t.Helper()
	var state [][]int
	err := r.begin(func(tx destructionTx) error {
		for _, table := range []string{"stories", "covers", "authors", "studios"} {
			ids, err := tx.ids("SELECT id FROM " + table + " ORDER BY id")
			if err != nil {
				return err
			}
			state = append(state, append([]int{}, ids...))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func checkSingular(t *testing.T, r destructionRun) {
	exec := func(t *testing.T, q string) {
		t.Helper()
		if err := r.begin(func(tx destructionTx) error { return tx.exec(q) }); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, singularSchema)
	run := testcases.Expect(t, 17)
	for name, want := range singularCases(false) {
		run(name, func(t *testing.T) {
			change := singularChanges[name]
			exec(t, resetSingular+change[0])
			err := r.begin(func(tx destructionTx) error {
				if err := tx.removeStory(1); err != nil {
					return err
				}
				if name == "rollback" {
					return errAbortScope
				}
				return nil
			})
			if name == "rollback" && !errtree.Exact(err, errAbortScope) || name != "rollback" && err != nil {
				t.Fatal(err)
			}
			if change[1] != "" {
				exec(t, change[1])
			}
			got := singularTrace{Partial: [][]int{}}
			var failedID int64
			poll := func(fault bool) (bool, error) {
				return r.poll(func(tx destructionTx, id int64, b destruction) error {
					if b.Owner != 1 || !slices.Equal(b.IDs, []int{70}) || b.Target != want.Target || id <= 0 || failedID != 0 && failedID != id {
						return errors.New("wrong singular job")
					}
					blocked, err := tx.removeStoryTarget(b)
					if err != nil {
						return err
					}
					got.Target, got.Blocked = b.Target, blocked
					if fault {
						failedID = id
						ids, err := tx.ids("SELECT id FROM covers")
						if err != nil || len(ids) != 0 {
							t.Fatal("cover still present", ids, err)
						}
						return errLineFault
					}
					return nil
				})
			}
			if name == "retry" || name == "retry-move" || name == "retry-reuse" {
				if worked, err := poll(true); !worked || !errors.Is(err, errLineFault) {
					t.Fatal(worked, err)
				}
				got.Partial = readSingular(t, r)
				if name == "retry-move" {
					exec(t, moveCover)
				} else if name == "retry-reuse" {
					exec(t, replaceCover)
				}
			}
			if want.Target != "" {
				if worked, err := poll(false); !worked || err != nil {
					t.Fatal(worked, err)
				}
			}
			if worked, err := poll(false); worked || err != nil {
				t.Fatal("extra job", worked, err)
			}
			got.Remaining = readSingular(t, r)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v want %+v", got, want)
			}
		})
	}
}
