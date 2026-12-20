package record_test

import (
	"database/sql"
	"encoding/json"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Private prototype of generated New and the insert half of Save. Only
// Stock has a known literal. Cost has no default, so even zero is a value.
type catalogItem struct {
	ID, Stock, Delivery, Cost int64
}

const itemDefaults = ", stock bigint NOT NULL DEFAULT 10, delivery bigint NOT NULL DEFAULT (abs(-9)), cost bigint NOT NULL)"

func newItem() catalogItem { return catalogItem{Stock: 10} }

func (item catalogItem) insertFields() record.Row[catalogItem] {
	base := newItem()
	fields := record.Row[catalogItem]{arel.Column[*catalogItem, int64]("cost").Set(item.Cost)}
	if item.Stock != base.Stock {
		fields = append(fields, arel.Column[*catalogItem, int64]("stock").Set(item.Stock))
	}
	if item.Delivery != base.Delivery {
		fields = append(fields, arel.Column[*catalogItem, int64]("delivery").Set(item.Delivery))
	}
	return fields
}

func TestCreationDefaults(t *testing.T) {
	runCase := testcases.Expect(t, 2)
	keys, writable := []string{"id"}, []string{"stock", "delivery", "cost"}
	runCase("postgres", func(t *testing.T) {
		ctx := t.Context()
		db := testdb.Postgres(t)
		if _, err := db.Exec(ctx, "CREATE TABLE items(id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY"+itemDefaults); err != nil {
			t.Fatal(err)
		}
		checkCreation(t, record.DB(db), record.NewStore[catalogItem]("", "items", keys, writable, nil))
	})
	runCase("sqlite", func(t *testing.T) {
		ctx := t.Context()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(ctx, "CREATE TABLE items(id integer PRIMARY KEY"+itemDefaults); err != nil {
			t.Fatal(err)
		}
		q := sqlite.From("", "items", []string{"id", "stock", "delivery", "cost"}, func(i *catalogItem) []any {
			return []any{&i.ID, &i.Stock, &i.Delivery, &i.Cost}
		})
		checkCreation(t, sqlite.DB(db), sqlite.NewStore("", "items", keys, writable, nil, q))
	})
}

func checkCreation[D any](t *testing.T, db D, store record.StoreFor[catalogItem, D]) {
	t.Helper()
	draft := newItem()
	empty, custom := draft, draft
	empty.Stock = 0
	custom.Delivery = 4
	explicit := append(empty.insertFields(), arel.Column[*catalogItem, int64]("delivery").Set(0))
	for _, tc := range []struct {
		fields          record.Row[catalogItem]
		stock, delivery int64
	}{
		{draft.insertFields(), 10, 9},
		{empty.insertFields(), 0, 9},
		{custom.insertFields(), 10, 4},
		{explicit, 0, 0},
	} {
		got, err := store.Create(t.Context(), db, tc.fields...)
		if err != nil || got.ID == 0 || got.Stock != tc.stock || got.Delivery != tc.delivery || got.Cost != 0 {
			t.Fatalf("want stock %d delivery %d, got %+v, %v", tc.stock, tc.delivery, got, err)
		}
		if persisted, err := store.Find(t.Context(), db, got.ID); err != nil || persisted != got {
			t.Fatal(persisted, got, err)
		}
	}
}

func TestRailsCreationDefaults(t *testing.T) {
	_, output := railsComparison(t, `
ActiveRecord::Base.connection.execute("CREATE TEMPORARY TABLE items(id bigserial PRIMARY KEY`+itemDefaults+`")
class Item < ActiveRecord::Base; end
ActiveRecord::Base.connection.execute("CREATE TEMPORARY TABLE preferences (id bigserial PRIMARY KEY, label text DEFAULT 'O''Connor', enabled boolean DEFAULT true, delta bigint DEFAULT -5, amount bigint DEFAULT 7, computed bigint DEFAULT (abs(-9)))")
class Preference < ActiveRecord::Base; end
draft = Item.new
puts JSON.generate([Preference.new.values_at(:label, :enabled, :delta, :amount, :computed), [draft.stock, draft.delivery, draft.cost, draft.changed?],
  *[{}, {stock: 0}, {delivery: 4}, {stock: 0, delivery: 0}].map do |attrs|
    item = Item.create!(cost: 0, **attrs).reload
    [item.stock, item.delivery, item.cost]
  end])
`)
	var got json.RawMessage
	if err := json.Unmarshal(output, &got); err != nil || string(got) != `[["O'Connor",true,-5,7,null],[10,null,null,false],[10,9,0],[0,9,0],[10,4,0],[0,0,0]]` {
		t.Fatalf("Rails defaults: %s (%v)", output, err)
	}
}

// Compare the distinct precedence rules exercised by TestCreationDefaults,
// TestSubscriberLookup, TestScopedSubscribers and TestScopedPlacements.
func TestRailsScopedCreation(t *testing.T) {
	_, output := railsComparison(t, `
db = ActiveRecord::Base.connection
db.execute("CREATE TEMP TABLE owners(id bigserial PRIMARY KEY)")
db.execute("CREATE TEMP TABLE items(id bigserial PRIMARY KEY, owner_id bigint REFERENCES owners, stock bigint DEFAULT 10, cost bigint)")
class Owner < ActiveRecord::Base
  has_many :items
end
class Item < ActiveRecord::Base
  belongs_to :owner, optional: true
end
a, b = Owner.create!, Owner.create!
scope = Item.where(stock: 1).create_with(stock: 2)
draft_owner = a.items.new(owner_id: b.id).owner_id
a.items.reset
puts JSON.generate([Item.new.stock, scope.new.stock, scope.new(stock: 3).stock,
  scope.create!(stock: 3).reload.stock, scope.create_with(nil).new.stock,
  scope.insert_all!([{stock: 3}], returning: %w[stock]).rows.first.first,
  scope.find_or_create_by!(stock: 1, cost: 4).reload.stock,
  draft_owner,
  *[a.items, a.items.where(owner_id: b.id), a.items.create_with(owner_id: b.id)].map do |q|
    q.insert_all!([{owner_id: b.id}], returning: %w[owner_id]).rows.first.first
  end])
`)
	var values []int
	if err := json.Unmarshal(output, &values); err != nil || !slices.Equal(values, []int{
		10, 2, 3, 3, 1, // default, scoped draft, explicit draft and create, reset
		2, 1, // bulk takes the scope, lookup takes the explicit match
		1, 1, 2, 2, // child draft, direct bulk, later equality, create_with
	}) {
		t.Fatalf("Rails scoped creation: %s (%v)", output, err)
	}
}
