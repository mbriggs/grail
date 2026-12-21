package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	queues "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestPermittedLabelRetry(t *testing.T) {
	t.Parallel()
	_, labels := labelAttempts(t)
	want := StockChange{ProductID: 1, Count: 29, Revision: 1}
	if !slices.Equal(labels, []StockChange{want, want}) {
		t.Fatal(labels)
	}
}

func TestRailsLabelParameters(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	query, labels := labelAttempts(t)
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activemodel/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-I"+root+"/actionview/lib", "-I"+root+"/activejob/lib", "testdata/label_parameters.rb")
	cmd.Stdin = strings.NewReader(query)
	out, err := cmd.CombinedOutput()
	var rails []StockChange
	if err != nil || json.Unmarshal(out, &rails) != nil || !slices.Equal(labels, rails) {
		t.Fatalf("Go %v, Rails %v %s", labels, err, out)
	}
}

func labelAttempts(t *testing.T) (string, []StockChange) {
	t.Helper()
	ctx, db := catalog(t)
	c := newLocationsClient(t, Stock{LabelAt: new(time.Time)}.Locations(db.DB))
	const count = "product[inventory_count]"
	for _, bad := range [][]string{nil, {"bad"}, {"-1"}, {"7", "9"}} {
		v := c.get()
		v[count] = bad
		c.post(v, 422)
	}
	v := c.get()
	v.Set(count, "29")
	v.Set("product[lock_version]", "57")
	c.post(v, 409)
	assertPending := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_pending").Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	assertPending(0)
	v = c.get()
	v.Set(count, "29")
	v.Set("product[product_id]", "2")
	v.Set("product[revision]", "998")
	v.Set("product[count]", "100")
	v.Set("product[password]", "private-password")
	v.Set("product[_aj_serialized]", "private-class")
	v.Set("product[credentials][token]", "private-token")
	v.Set("session", "private-session")
	c.post(v, 303)
	query := v.Encode()
	offline := errors.New("printer offline")
	runner := queues.Runner[StockChange]{Queue: Labels, Rules: []queues.Rule[StockChange]{{
		Name: "printer", Attempts: 2, Wait: job.Fixed(0, 0),
		Match: func(e error) bool { return errors.Is(e, offline) },
	}}}
	var labels []StockChange
	var id int64
	poll, registerErr := runner.Handle(func(_ context.Context, jobID int64, label StockChange) error {
		if jobID != id {
			t.Fatal("unexpected label job", jobID)
		}
		labels = append(labels, label)
		if len(labels) == 1 {
			return offline
		}
		return nil
	}).Poll(db.DB)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for attempt := range 2 {
		assertPending(1)
		var stored int64
		var payload, environment []byte
		var attempts int
		err := db.QueryRowContext(ctx, "SELECT id,payload,environment,attempts FROM grail_jobs_pending WHERE queue=?", string(Labels)).Scan(&stored, &payload, &environment, &attempts)
		if err != nil || attempts != attempt || attempt > 0 && stored != id {
			t.Fatal(stored, attempts, err)
		}
		id = stored
		// Check the stored keys too. A typed decoder ignores additional fields.
		var fields map[string]int64
		if json.Unmarshal(payload, &fields) != nil || len(fields) != 3 || fields["product_id"] != 1 || fields["count"] != 29 || fields["revision"] != 1 || len(environment) != 0 {
			t.Fatal("unexpected label payload or environment")
		}
		worked, err := poll(ctx)
		if !worked || attempt == 0 && !errors.Is(err, offline) || attempt == 1 && err != nil {
			t.Fatal(worked, err)
		}
		if attempt == 0 {
			// A later edit must not change the retry's snapshot.
			p := inventory.Products
			if _, err := p.Update(ctx, sqlite.Wrap(db.DB), 1, 1, p.InventoryCount.Set(55)); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertPending(0)
	return query, labels
}
