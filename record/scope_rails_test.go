package record_test

import (
	"encoding/json"
	"slices"
	"testing"

	"grail/arel"
	"grail/record"
)

// Each room has every combination of unread and connected. The final
// Rails queries deliberately widen room 1 to expose unsafe translations.
func TestRailsRoomScopes(t *testing.T) {
	const setup = `CREATE TEMP TABLE memberships(id integer PRIMARY KEY,room_id integer,unread boolean,connected boolean);
 INSERT INTO memberships SELECT i,1+(i-1)/4,(i-1)%2=1,(i-1)%4>=2 FROM generate_series(1,8) AS i`
	db, out := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Membership < ActiveRecord::Base
  scope :unread, -> { where(unread: true) }
  scope :connected, -> { where(connected: true) }
end
m = Membership
room = m.where(room_id: 1)
q = room.unread
queries = {
  union: q.or(room.connected), intersection: q.and(room.connected),
  replace: q.rewhere(unread: false), merge: q.merge(m.where(unread: false)),
  remove: q.unscope(where: :unread), reorder: q.order(:id).reorder(id: :desc),
  original: q, conflict: q.where(room_id: 2),
  unbounded_or: q.or(m.connected), invert: q.invert_where,
  replace_owner: q.rewhere(room_id: 2), merge_owner: q.merge(m.where(room_id: 2)),
  remove_owner: q.unscope(where: :room_id)
}
puts JSON.generate(queries.transform_values { |s| s.order(:id).ids })
`)
	var actual map[string][]int32
	if err := json.Unmarshal(out, &actual); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	checkRails := func(name string, want []int32) {
		t.Helper()
		if got, ok := actual[name]; !ok || !slices.Equal(got, want) {
			t.Errorf("Rails %s: %v want %v", name, got, want)
		}
	}
	checkRails("unbounded_or", []int32{2, 3, 4, 7, 8})
	checkRails("invert", []int32{1, 3, 5, 6, 7, 8})
	checkRails("replace_owner", []int32{6, 8})
	checkRails("merge_owner", []int32{6, 8})
	checkRails("remove_owner", []int32{2, 4, 6, 8})
	ctx := t.Context()
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type membership struct{}
	id := arel.Column[*membership, int32]("id")
	owner := arel.Column[*membership, int32]("room_id")
	unread := arel.Column[*membership, bool]("unread").Eq(true)
	connected := arel.Column[*membership, bool]("connected").Eq(true)
	room := record.From[membership]("", "memberships").Where(owner.Eq(1))
	q := room.Where(unread)
	// Branch from the authorized base to replace a filter. Appending a
	// second filter on the same column is instead an intersection.
	for _, tc := range []struct {
		name  string
		scope record.Relation[membership]
		want  []int32
	}{
		{"union", room.Where(unread.Or(connected)), []int32{2, 3, 4}},
		{"intersection", q.Where(connected), []int32{4}},
		{"replace", room.Where(unread.Not()), []int32{1, 3}},
		{"merge", room.Where(unread.Not()), []int32{1, 3}},
		{"remove", room, []int32{1, 2, 3, 4}},
		{"reorder", q.Order(id.Asc()).Reorder(id.Desc()), []int32{4, 2}},
		{"original", q, []int32{2, 4}},
		{"conflict", q.Where(owner.Eq(2)), nil},
	} {
		checkRails(tc.name, tc.want)
		got, err := record.Pluck(ctx, db, id.SelectFrom(tc.scope.Order(id.Asc())))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, %v want %v", tc.name, got, err, tc.want)
		}
	}
}
