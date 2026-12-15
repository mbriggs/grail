package record_test

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"grail/record"
)

type destroyVeto string

func (v destroyVeto) Error() string { return "cannot delete " + string(v) }

// The parent guard follows the dependent association. A child that ran its
// after-destroy work can still lose its commit callback to a later veto.
var destroyCases = []struct {
	stop, trace string
	err         error
}{
	{"line1", "line1", destroyVeto("line1")},
	{"line2", "line1 deleted1 line2", destroyVeto("line2")},
	{"order", "line1 deleted1 line2 deleted2 order", destroyVeto("order")},
	{"stale", "line1 deleted1 line2 deleted2 order", record.ErrStale},
	{"success", "line1 deleted1 line2 deleted2 order deleted committed1 committed2", nil},
}

func (e orderEditor[D]) destroy(ctx context.Context, callbacks func(D) record.TransactionCallbacks, stop string, events *[]string) error {
	log := func(event string) { *events = append(*events, event) }
	return e.begin(func(tx D) error {
		lines, err := e.load(ctx, tx, 1)
		if err != nil {
			return err
		}
		slices.SortFunc(lines, func(a, b editLine) int { return cmp.Compare(a.ID, b.ID) })
		for _, line := range lines {
			event := fmt.Sprintf("line%d", line.ID)
			log(event)
			if event == stop {
				return destroyVeto(event)
			}
			if _, err := e.lines.Destroy(ctx, tx, 1, line.ID); err != nil {
				return err
			}
			log(fmt.Sprintf("deleted%d", line.ID))
			if err := callbacks(tx).AfterCommit(func() { log(fmt.Sprintf("committed%d", line.ID)) }); err != nil {
				return err
			}
		}
		log("order")
		if stop == "order" {
			return destroyVeto("order")
		}
		if _, err := e.orders.Destroy(ctx, tx, 1, 0); err != nil {
			return err
		}
		log("deleted")
		return nil
	})
}

func destroyHistories[D any](t *testing.T, e orderEditor[D], db D, exec func(string), callbacks func(D) record.TransactionCallbacks, unchanged func(int64)) {
	for _, tc := range destroyCases {
		t.Run("destroy/"+tc.stop, func(t *testing.T) {
			ctx := t.Context()
			exec(resetOrders)
			var version int64
			if tc.stop == "stale" {
				exec("UPDATE orders SET lock_version=1 WHERE id=1")
				version = 1
			}
			var events []string
			err := e.destroy(ctx, callbacks, tc.stop, &events)
			if !errors.Is(err, tc.err) || strings.Join(events, " ") != tc.trace {
				t.Fatalf("got %v, %v want %s, %v", events, err, tc.trace, tc.err)
			}
			if err != nil {
				unchanged(version)
				return
			}
			if _, err := e.orders.Find(ctx, db, 1); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("deleted order: %v", err)
			}
			other, err := e.orders.Find(ctx, db, 2)
			if err != nil || other != (editOrder{2, 4, 0}) {
				t.Fatalf("other order: %+v, %v", other, err)
			}
			for id, want := range map[int64][]editLine{1: nil, 2: {{3, 2, 4, 10}}} {
				lines, err := e.load(ctx, db, id)
				if err != nil || !slices.Equal(lines, want) {
					t.Fatalf("order %d lines: %v, %v", id, lines, err)
				}
			}
		})
	}
}

func TestRailsDependentDestroy(t *testing.T) {
	_, out := railsComparison(t, `
db = ActiveRecord::Base.connection
db.execute("CREATE TEMP TABLE orders(id integer PRIMARY KEY,total integer,lock_version integer);
 CREATE TEMP TABLE lines(id integer PRIMARY KEY,order_id integer REFERENCES orders,units integer,assignee integer)")
class Line < ActiveRecord::Base
  before_destroy do
    $events << "line#{id}"
    throw :abort if $stop == "line#{id}"
  end
  after_destroy { $events << "deleted#{id}" }
  after_destroy_commit { $events << "committed#{id}" }
end
class Order < ActiveRecord::Base
  has_many :lines, -> { order(:id) }, dependent: :destroy
  before_destroy do
    $events << "order"
    throw :abort if $stop == "order"
  end
  after_destroy { $events << "deleted" }
end
results = %w[line1 line2 order stale success].map do |stop|
  db.execute("`+resetOrders+`")
  $stop, $events = stop, []
  order = Order.find(1)
  Order.where(id: 1).update_all(lock_version: 1) if stop == "stale"
  begin
    order.destroy!
    raise "unexpected deletion" unless stop == "success"
  rescue ActiveRecord::RecordNotDestroyed => e
    target = e.record.is_a?(Line) ? "line#{e.record.id}" : "order"
    raise unless target == stop
  rescue ActiveRecord::StaleObjectError
    raise unless stop == "stale"
  end
  raise unless Order.order(:id).ids == (stop == "success" ? [2] : [1,2])
  raise unless Line.order(:id).ids == (stop == "success" ? [3] : [1,2,3])
  $events.join(" ")
end
puts JSON.generate(results)
`)
	var traces []string
	if err := json.Unmarshal(out, &traces); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	var want []string
	for _, tc := range destroyCases {
		want = append(want, tc.trace)
	}
	if !slices.Equal(traces, want) {
		t.Fatalf("Rails %q want %q", traces, want)
	}
}
