package record_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

const throughSchema = `
CREATE TABLE posts(tenant integer,number integer,PRIMARY KEY(tenant,number));
CREATE TABLE tags(tenant integer,number integer,PRIMARY KEY(tenant,number));
CREATE TABLE links(tenant integer,post_no integer,tag_no integer,
 PRIMARY KEY(tenant,post_no,tag_no),
 FOREIGN KEY(tenant,post_no) REFERENCES posts(tenant,number) ON DELETE CASCADE,
 FOREIGN KEY(tenant,tag_no) REFERENCES tags(tenant,number) ON DELETE CASCADE);`

const resetThrough = `
DELETE FROM links; DELETE FROM posts; DELETE FROM tags;
INSERT INTO posts VALUES(1,7),(1,8),(2,7),(2,8);
INSERT INTO tags VALUES(1,1),(1,2),(2,1),(2,2),(2,3);
INSERT INTO links VALUES(1,7,1),(1,7,2),(1,8,2),(2,7,1),(2,7,2),(2,7,3),(2,8,2);`

func TestRailsAsyncThrough(t *testing.T) {
	src, err := os.ReadFile("testdata/destroy_through.rb")
	if err != nil {
		t.Fatal(err)
	}
	_, out := railsComparison(t, string(src), "RUBYLIB="+os.Getenv("GRAIL_RAILS_ROOT")+"/activejob/lib", "SCHEMA="+throughSchema, "RESET="+resetThrough)
	var got map[string]throughTrace
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	want := throughCases(false)
	retry := want["retry"]
	retry.Partial = [][2]int{{1, 2}, {2, 1}, {2, 2}, {2, 3}}
	want["retry"] = retry
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Rails %s want %+v", out, want)
	}
}

type throughTrace struct {
	Blocked              bool
	Posts, Tags, Partial [][2]int
	Links                [][3]int
}

func throughCases(orphansOnly bool) map[string]throughTrace {
	other := throughTrace{
		Posts:   [][2]int{{1, 8}, {2, 7}, {2, 8}},
		Tags:    [][2]int{{2, 1}, {2, 2}, {2, 3}},
		Links:   [][3]int{{2, 7, 1}, {2, 7, 2}, {2, 7, 3}, {2, 8, 2}},
		Partial: [][2]int{},
	}
	shared := other
	shared.Tags = append([][2]int{{1, 2}}, other.Tags...)
	shared.Links = append([][3]int{{1, 8, 2}}, other.Links...)
	recreated := shared
	recreated.Posts = append([][2]int{{1, 7}}, other.Posts...)
	recreated.Tags = append([][2]int{{1, 1}}, shared.Tags...)
	recreated.Blocked = true
	moved := shared
	moved.Tags = recreated.Tags
	moved.Links = append([][3]int{{1, 8, 1}}, shared.Links...)
	if !orphansOnly {
		shared, moved = other, other
	}
	retry := shared
	retry.Partial = recreated.Tags
	return map[string]throughTrace{"shared": shared, "move": moved, "retry": retry, "recreate": recreated}
}

func (tx destructionTx) removePost(tenant, post int) error {
	// Lock before capturing the set. Cascading the post removes its links.
	owners, err := tx.ids("SELECT number FROM posts WHERE tenant=$1 AND number=$2"+tx.forUpdate, tenant, post)
	if err != nil || len(owners) == 0 {
		return err
	}
	tags, err := tx.ids("SELECT tag_no FROM links WHERE tenant=$1 AND post_no=$2 ORDER BY tag_no", tenant, post)
	if err != nil {
		return err
	}
	if err := tx.exec("DELETE FROM posts WHERE tenant=$1 AND number=$2", tenant, post); err != nil || len(tags) == 0 {
		return err
	}
	return tx.enqueue(destruction{Tenant: tenant, Owner: post, IDs: tags})
}

func (tx destructionTx) removeTags(batch destruction, orphansOnly, fail bool) (bool, error) {
	owners, err := tx.ids("SELECT number FROM posts WHERE tenant=$1 AND number=$2", batch.Tenant, batch.Owner)
	if err != nil || len(owners) > 0 {
		return len(owners) > 0, err
	}
	for _, id := range batch.IDs {
		if fail && id == 2 {
			return false, lineFault
		}
		statement := "DELETE FROM tags WHERE tenant=$1 AND number=$2"
		if orphansOnly {
			// A concurrent link holds a key-share lock. Take a new snapshot
			// after waiting. SQLite already holds the writer reservation.
			if tx.forUpdate != "" {
				if _, err := tx.ids("SELECT number FROM tags WHERE tenant=$1 AND number=$2"+tx.forUpdate, batch.Tenant, id); err != nil {
					return false, err
				}
			}
			statement += " AND NOT EXISTS (SELECT 1 FROM links WHERE tenant=$1 AND tag_no=$2)"
		}
		if err := tx.exec(statement, batch.Tenant, id); err != nil {
			return false, err
		}
	}
	return false, nil
}

func TestPostgresAsyncThrough(t *testing.T) {
	db := testdb.Postgres(t, job.Migrations())
	r := postgresDestruction(t, db, "post.tags")
	checkThrough(t, r)
	for _, commit := range []bool{false, true} {
		t.Run(map[bool]string{true: "commit", false: "rollback"}[commit], func(t *testing.T) {
			prepareThrough(t, r, "shared")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			writer, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Rollback(ctx)
			if _, err := writer.Exec(ctx, moveTag); err != nil {
				t.Fatal(err)
			}
			pid := make(chan int32, 1)
			done := make(chan error, 1)
			go func() {
				worked, err := r.poll(func(tx destructionTx, _ int64, b destruction) error {
					ids, err := tx.ids("SELECT pg_backend_pid()")
					if err != nil {
						return err
					}
					pid <- int32(ids[0])
					_, err = tx.removeTags(b, true, false)
					return err
				})
				if !worked && err == nil {
					err = errors.New("cleanup not claimed")
				}
				done <- err
			}()
			select {
			case id := <-pid:
				testdb.WaitForBlock(t, ctx, writer, id, done)
			case err := <-done:
				t.Fatal("early cleanup", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			scenario := "shared"
			if commit {
				err = writer.Commit(ctx)
				scenario = "move"
			} else {
				err = writer.Rollback(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			got := throughTrace{Partial: [][2]int{}}
			checkThroughState(t, r, got, throughCases(true)[scenario])
		})
	}
}

func TestSQLiteAsyncThrough(t *testing.T) {
	checkThrough(t, sqliteDestruction(t, "post.tags"))
}

const moveTag = "INSERT INTO links VALUES(1,8,1)"

func prepareThrough(t *testing.T, r destructionRun, scenario string) {
	t.Helper()
	err := r.begin(func(tx destructionTx) error {
		if err := tx.exec(resetThrough); err != nil {
			return err
		}
		return tx.removePost(1, 7)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.begin(func(tx destructionTx) error {
		switch scenario {
		case "move":
			return tx.exec(moveTag)
		case "recreate":
			return tx.exec("INSERT INTO posts VALUES(1,7)")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func checkThrough(t *testing.T, r destructionRun) {
	if err := r.begin(func(tx destructionTx) error { return tx.exec(throughSchema) }); err != nil {
		t.Fatal(err)
	}
	run := testcases.Expect(t, 8)
	for mode, orphansOnly := range map[string]bool{"targets": false, "orphans": true} {
		for scenario, want := range throughCases(orphansOnly) {
			run(mode+"/"+scenario, func(t *testing.T) {
				prepareThrough(t, r, scenario)
				got := throughTrace{Partial: [][2]int{}}
				var failedID int64
				poll := func(fail bool) (bool, error) {
					return r.poll(func(tx destructionTx, id int64, b destruction) error {
						if b.Tenant != 1 || b.Owner != 7 || !slices.Equal(b.IDs, []int{1, 2}) || failedID != 0 && failedID != id {
							return errors.New("wrong composite keys or retry ID")
						}
						if fail {
							failedID = id
						}
						blocked, err := tx.removeTags(b, orphansOnly, fail)
						got.Blocked = blocked
						return err
					})
				}
				if scenario == "retry" {
					if worked, err := poll(true); !worked || !errors.Is(err, lineFault) {
						t.Fatal(worked, err)
					}
					got.Partial = readThrough(t, r).Tags
				}
				if worked, err := poll(false); !worked || err != nil {
					t.Fatal(worked, err)
				}
				if worked, err := poll(false); worked || err != nil {
					t.Fatal("extra job", worked, err)
				}
				checkThroughState(t, r, got, want)
			})
		}
	}
}

func checkThroughState(t *testing.T, r destructionRun, got, want throughTrace) {
	t.Helper()
	state := readThrough(t, r)
	got.Tags, got.Posts, got.Links = state.Tags, state.Posts, state.Links
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func readThrough(t *testing.T, r destructionRun) throughTrace {
	t.Helper()
	var out throughTrace
	err := r.begin(func(tx destructionTx) error {
		for _, tenant := range []int{1, 2} {
			tags, err := tx.ids("SELECT number FROM tags WHERE tenant=$1 ORDER BY number", tenant)
			if err != nil {
				return err
			}
			for _, id := range tags {
				out.Tags = append(out.Tags, [2]int{tenant, id})
			}
			posts, err := tx.ids("SELECT number FROM posts WHERE tenant=$1 ORDER BY number", tenant)
			if err != nil {
				return err
			}
			for _, post := range posts {
				out.Posts = append(out.Posts, [2]int{tenant, post})
				ids, err := tx.ids("SELECT tag_no FROM links WHERE tenant=$1 AND post_no=$2 ORDER BY tag_no", tenant, post)
				if err != nil {
					return err
				}
				for _, id := range ids {
					out.Links = append(out.Links, [3]int{tenant, post, id})
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
