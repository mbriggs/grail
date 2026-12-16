package record_test

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

const singularSchema = `
CREATE TABLE stories(id integer PRIMARY KEY, writer_id integer, writer_type text CHECK (writer_type IN ('Author','Studio')));
CREATE TABLE covers(id integer PRIMARY KEY, story_id integer NOT NULL UNIQUE);
CREATE TABLE authors(id integer PRIMARY KEY);
CREATE TABLE studios(id integer PRIMARY KEY);`

const resetSingular = `
DELETE FROM stories; DELETE FROM covers; DELETE FROM authors; DELETE FROM studios;
INSERT INTO stories(id) VALUES(1),(2);
INSERT INTO authors VALUES(7);
INSERT INTO studios VALUES(7);`

const moveCover = "UPDATE covers SET story_id=2 WHERE id=7"

var singularChanges = map[string][2]string{
	"cover":      {"INSERT INTO covers VALUES(7,1)", ""},
	"rollback":   {"INSERT INTO covers VALUES(7,1)", ""},
	"recreate":   {"INSERT INTO covers VALUES(7,1)", "INSERT INTO stories(id) VALUES(1)"},
	"move":       {"INSERT INTO covers VALUES(7,1)", moveCover},
	"late":       {"INSERT INTO covers VALUES(7,1)", "DELETE FROM covers; INSERT INTO covers VALUES(8,1)"},
	"retry":      {"INSERT INTO covers VALUES(7,1)", ""},
	"retry-move": {"INSERT INTO covers VALUES(7,1)", ""},
	"author":     {"UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=1", ""},
	"studio":     {"UPDATE stories SET writer_type='Studio',writer_id=7 WHERE id=1", ""},
	"adopt":      {"UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=1", "UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=2"},
	"collision":  {"UPDATE stories SET writer_type='Author',writer_id=7 WHERE id=1", "UPDATE stories SET writer_type='Studio',writer_id=7 WHERE id=2"},
	"replace":    {"UPDATE stories SET writer_type='Studio',writer_id=7 WHERE id=1", "INSERT INTO stories VALUES(1,7,'Author')"},
	"missing":    {"UPDATE stories SET writer_type='Author',writer_id=8 WHERE id=1", "INSERT INTO authors VALUES(8)"},
}

type singularTrace struct {
	Target             string
	Blocked            bool
	Partial, Remaining [][]int // stories, covers, authors, studios
}

func singularCases(rails bool) map[string]singularTrace {
	gone := [][]int{{2}, {}, {7}, {7}}
	kept := [][]int{{2}, {7}, {7}, {7}}
	author := [][]int{{2}, {}, {}, {7}}
	moved, adopted := kept, gone
	if rails {
		moved, adopted = gone, author
	}
	return map[string]singularTrace{
		"cover":      {"Cover", false, [][]int{}, gone},
		"rollback":   {"", false, [][]int{}, [][]int{{1, 2}, {7}, {7}, {7}}},
		"recreate":   {"Cover", true, [][]int{}, [][]int{{1, 2}, {7}, {7}, {7}}},
		"move":       {"Cover", false, [][]int{}, moved},
		"late":       {"Cover", false, [][]int{}, [][]int{{2}, {8}, {7}, {7}}},
		"retry":      {"Cover", false, kept, gone},
		"retry-move": {"Cover", false, kept, moved},
		"author":     {"Author", false, [][]int{}, author},
		"studio":     {"Studio", false, [][]int{}, [][]int{{2}, {}, {7}, {}}},
		"adopt":      {"Author", false, [][]int{}, adopted},
		"collision":  {"Author", false, [][]int{}, author},
		"replace":    {"Studio", true, [][]int{}, [][]int{{1, 2}, {}, {7}, {7}}},
		"missing":    {"", false, [][]int{}, [][]int{{2}, {}, {7, 8}, {7}}},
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
	_, data := railsComparison(t, string(script), "RUBYLIB="+os.Getenv("GRAIL_RAILS_ROOT")+"/activejob/lib", "SCHEMA="+singularSchema, "RESET="+resetSingular, "CASES="+string(cases))
	var got map[string]singularTrace
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("%v %s", err, data)
	}
	for name, want := range singularCases(true) {
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s got %+v want %+v", name, got[name], want)
		}
	}
}

// A story owns its cover and retires its writer only if no other story
// claims that writer. The two writer tables have independent ID spaces.
var singularTargets = []struct{ name, capture, lock, remove string }{
	{"Cover", "SELECT id FROM covers WHERE story_id=$1", "", "DELETE FROM covers WHERE id=$1 AND story_id=$2"},
	{"Author", "SELECT a.id FROM authors a JOIN stories s ON s.writer_id=a.id WHERE s.id=$1 AND s.writer_type='Author'",
		"SELECT id FROM authors WHERE id=$1 FOR UPDATE",
		"DELETE FROM authors WHERE id=$1 AND NOT EXISTS (SELECT 1 FROM stories WHERE writer_type='Author' AND writer_id=$1)"},
	{"Studio", "SELECT a.id FROM studios a JOIN stories s ON s.writer_id=a.id WHERE s.id=$1 AND s.writer_type='Studio'",
		"SELECT id FROM studios WHERE id=$1 FOR UPDATE",
		"DELETE FROM studios WHERE id=$1 AND NOT EXISTS (SELECT 1 FROM stories WHERE writer_type='Studio' AND writer_id=$1)"},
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
	for _, commit := range []bool{true, false} {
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

func TestSQLiteAsyncSingular(t *testing.T) {
	checkSingular(t, sqliteDestruction(t, "story.targets"))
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
	run := testcases.Expect(t, 13)
	for name, want := range singularCases(false) {
		run(name, func(t *testing.T) {
			change := singularChanges[name]
			exec(t, resetSingular+change[0])
			err := r.begin(func(tx destructionTx) error {
				if err := tx.removeStory(1); err != nil {
					return err
				}
				if name == "rollback" {
					return abortScope
				}
				return nil
			})
			if name == "rollback" && err != abortScope || name != "rollback" && err != nil {
				t.Fatal(err)
			}
			if change[1] != "" {
				exec(t, change[1])
			}
			got := singularTrace{Partial: [][]int{}}
			var failedID int64
			poll := func(fault bool) (bool, error) {
				return r.poll(func(tx destructionTx, id int64, b destruction) error {
					if b.Owner != 1 || !slices.Equal(b.IDs, []int{7}) || b.Target != want.Target || id <= 0 || failedID != 0 && failedID != id {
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
						return lineFault
					}
					return nil
				})
			}
			if name == "retry" || name == "retry-move" {
				if worked, err := poll(true); !worked || !errors.Is(err, lineFault) {
					t.Fatal(worked, err)
				}
				got.Partial = readSingular(t, r)
				if name == "retry-move" {
					exec(t, moveCover)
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
