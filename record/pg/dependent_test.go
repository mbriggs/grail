package pg_test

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

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

type destroyVeto string

func (v destroyVeto) Error() string { return "cannot delete " + string(v) }

// The parent guard follows the dependent association. A child that ran its
// after-destroy work can still lose its commit callback to a later veto.
var destroyCases = []struct {
	err         error
	stop, trace string
}{
	{stop: "line1", trace: "line1", err: destroyVeto("line1")},
	{stop: "line2", trace: "line1 deleted1 line2", err: destroyVeto("line2")},
	{stop: "order", trace: "line1 deleted1 line2 deleted2 order", err: destroyVeto("order")},
	{stop: "stale", trace: "line1 deleted1 line2 deleted2 order", err: record.ErrStale},
	{stop: "success", trace: "line1 deleted1 line2 deleted2 order deleted committed1 committed2", err: nil},
}

var collectionCases = []struct {
	method, stop, trace string
	remaining           []int64
}{
	{"relation", "line1", "line1 line2 deleted2 committed2", []int64{1}},
	{"destroy_by", "line2", "line1 deleted1 committed1 line2", []int64{2}},
	{"association", "line2", "line1 deleted1 line2", []int64{1, 2}},
}

func (e orderEditor) destroy(ctx context.Context, db record.DB, callbacks func(record.DB) record.TransactionCallbacks, method, stop string, events *[]string) error {
	log := func(event string) { *events = append(*events, event) }
	remove := func(tx record.DB, id int64) error {
		event := fmt.Sprintf("line%d", id)
		log(event)
		if event == stop {
			return destroyVeto(event)
		}
		if _, err := e.lines.Destroy(ctx, tx, 1, id); err != nil {
			return err
		}
		log(fmt.Sprintf("deleted%d", id))
		return callbacks(tx).AfterCommit(func() { log(fmt.Sprintf("committed%d", id)) })
	}
	load := func(db record.DB) ([]editLine, error) {
		lines, err := e.load(ctx, db, 1)
		slices.SortFunc(lines, func(a, b editLine) int { return cmp.Compare(a.ID, b.ID) })
		return lines, err
	}
	if method == "relation" || method == "destroy_by" {
		// Active Record's relation continues after a callback veto. A database
		// error still stops the loop. Each child owns its transaction.
		lines, err := load(db)
		if err != nil {
			return err
		}
		for _, line := range lines {
			err := e.begin(ctx, func(tx record.DB) error { return remove(tx, line.ID) })
			// A veto joined with a rollback failure must still stop the loop.
			if err != nil && !errtree.Exact(err, destroyVeto(stop)) {
				return err
			}
		}
		return nil
	}
	return e.begin(ctx, func(tx record.DB) error {
		lines, err := load(tx)
		if err != nil {
			return err
		}
		for _, line := range lines {
			if err := remove(tx, line.ID); err != nil {
				return err
			}
		}
		if method == "association" {
			return nil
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

func destroyHistories(t *testing.T, e orderEditor, db record.DB, exec func(string), callbacks func(record.DB) record.TransactionCallbacks, unchanged func(int64)) {
	for _, tc := range collectionCases {
		t.Run("destroy/"+tc.method, func(t *testing.T) {
			exec(resetOrders)
			var events []string
			var wantErr error
			if tc.method == "association" {
				wantErr = destroyVeto(tc.stop)
			}
			err := e.destroy(t.Context(), db, callbacks, tc.method, tc.stop, &events)
			if !errors.Is(err, wantErr) || strings.Join(events, " ") != tc.trace {
				t.Fatalf("got %v, %v want %s, %v", events, err, tc.trace, wantErr)
			}
			for id, want := range map[int64][]int64{1: tc.remaining, 2: {3}} {
				if _, err := e.orders.Find(t.Context(), db, id); err != nil {
					t.Fatal(err)
				}
				lines, err := e.load(t.Context(), db, id)
				var ids []int64
				for _, line := range lines {
					ids = append(ids, line.ID)
				}
				slices.Sort(ids)
				if err != nil || !slices.Equal(ids, want) {
					t.Fatalf("order %d lines %v want %v: %v", id, ids, want, err)
				}
			}
		})
	}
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
			err := e.destroy(ctx, db, callbacks, "parent", tc.stop, &events)
			if !errors.Is(err, tc.err) || strings.Join(events, " ") != tc.trace {
				t.Fatalf("got %v, %v want %s, %v", events, err, tc.trace, tc.err)
			}
			if err != nil {
				unchanged(version)
				return
			}
			if _, findErr := e.orders.Find(ctx, db, 1); !errors.Is(findErr, sql.ErrNoRows) {
				t.Fatalf("deleted order: %v", findErr)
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
%w[relation destroy_by association].each do |method|
  db.execute("`+resetOrders+`")
  $events, $stop = [], method == "relation" ? "line1" : "line2"
  case method
  when "relation"
    Line.where(order_id: 1).order(:id).destroy_all
    remaining = [1, 3]
  when "destroy_by"
    Line.order(:id).destroy_by(order_id: 1)
    remaining = [2, 3]
  when "association"
    begin
      Order.find(1).lines.destroy_all
      raise "missing veto"
    rescue ActiveRecord::RecordNotDestroyed => e
      raise unless e.record.is_a?(Line) && e.record.id == 2
    end
    remaining = [1, 2, 3]
  end
  raise unless Order.order(:id).ids == [1, 2] && Line.order(:id).ids == remaining
  results << $events.join(" ")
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
	for _, tc := range collectionCases {
		want = append(want, tc.trace)
	}
	if !slices.Equal(traces, want) {
		t.Fatalf("Rails %q want %q", traces, want)
	}
}
