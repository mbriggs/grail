package pg_test

import (
	"database/sql"
	"encoding/json"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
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
	room := pgRelation[membership]("", "memberships").Where(owner.Eq(1))
	q := room.Where(unread)
	// Branch from the authorized base to replace a filter. Appending a
	// second filter on the same column is instead an intersection.
	for _, tc := range []struct {
		name  string
		want  []int32
		scope record.Relation[membership]
	}{
		{name: "union", scope: room.Where(unread.Or(connected)), want: []int32{2, 3, 4}},
		{name: "intersection", scope: q.Where(connected), want: []int32{4}},
		{name: "replace", scope: room.Where(unread.Not()), want: []int32{1, 3}},
		{name: "merge", scope: room.Where(unread.Not()), want: []int32{1, 3}},
		{name: "remove", scope: room, want: []int32{1, 2, 3, 4}},
		{name: "reorder", scope: q.Order(id.Asc()).Reorder(id.Desc()), want: []int32{4, 2}},
		{name: "original", scope: q, want: []int32{2, 4}},
		{name: "conflict", scope: q.Where(owner.Eq(2)), want: nil},
	} {
		checkRails(tc.name, tc.want)
		got, err := record.Pluck(ctx, pgdb.Wrap(db), id.SelectFrom(tc.scope.Order(id.Asc())))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, %v want %v", tc.name, got, err, tc.want)
		}
	}
}

// The most recent direct belongs only to another user. Limiting the rooms
// before joining would leave the viewer with no rows.
const membershipSetup = `CREATE TEMP TABLE rooms(id integer PRIMARY KEY, kind text, activity integer);
 CREATE TEMP TABLE memberships(id integer PRIMARY KEY, room_id integer REFERENCES rooms, user_id integer);
 INSERT INTO rooms VALUES(1,'direct',10),(2,'direct',20),(3,'open',30),(4,'direct',40);
 INSERT INTO memberships VALUES(1,1,1),(2,2,1),(3,3,1),(4,4,2),(5,2,2)`

var membershipResults = map[string][]int32{
	"merged": {2}, "before_join": {}, "append": {1, 2}, "replace": {2, 1},
	"fallback": {2, 1}, "explicit": {1, 2}, "restored": {2, 1},
	"by_room": {2}, "by_user": {1, 2},
}

func TestRailsMembershipOrdering(t *testing.T) {
	_, out := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+membershipSetup+`")
class Room < ActiveRecord::Base
  scope :directs, -> { where(kind: "direct") }
end
class Membership < ActiveRecord::Base
  belongs_to :room
end
joined = Membership.joins(:room)
viewer = joined.where(user_id: 1)
recent = Room.directs.order(activity: :desc)
q = viewer.merge(Room.directs.fallback_order(activity: :desc))
groups = joined.merge(Room.directs).group(:user_id).having("COUNT(*) >= 2")
puts JSON.generate({
  merged: viewer.merge(recent.limit(1)).pluck(:id),
  before_join: viewer.where(room_id: recent.limit(1).select(:id)).pluck(:id),
  append: viewer.order(:id).merge(recent).pluck(:id),
  replace: viewer.order(:id).merge(Room.directs.reorder(activity: :desc)).pluck(:id),
  fallback: q.pluck(:id),
  explicit: q.order(:id).pluck(:id),
  restored: q.order(:id).unscope(:order).pluck(:id),
  by_room: groups.regroup(:room_id).order(:room_id).pluck(:room_id),
  by_user: groups.order(:user_id).pluck(:user_id)
})
`)
	var rails map[string][]int32
	if err := json.Unmarshal(out, &rails); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	for name, want := range membershipResults {
		if got, ok := rails[name]; !ok || !slices.Equal(got, want) {
			t.Errorf("%s: Rails %v want %v", name, got, want)
		}
	}
}

func TestMembershipOrdering(t *testing.T) {
	type membership struct{}
	type room struct {
		Kind     string
		ID       int32
		Activity int32
	}
	id := arel.Column[*membership, int32]("id")
	userID := arel.Column[*membership, int32]("user_id")
	roomID := arel.Column[*membership, int32]("room_id")
	key := arel.Column[*room, int32]("id")
	kind := arel.Column[*room, string]("kind")
	activity := arel.Column[*room, int32]("activity")
	directs := pgRelation[room]("", "rooms").Where(kind.Eq("direct"))
	members := pgRelation[membership]("", "memberships")
	joined := members.Join(arel.On(roomID, directs, key))
	viewer := joined.Where(userID.Eq(1))
	recent := sqlcore.OrderFrom[*membership]("rooms", activity.Desc())
	ordered := viewer.Order(id.Asc())
	groupable := joined.Having(arel.Count[*membership]().Gte(2))
	top := directs.Order(activity.Desc()).Limit(1)
	queries := map[string]arel.Projection[int32]{
		"merged":      id.SelectFrom(viewer.Order(recent).Limit(1)),
		"before_join": id.SelectFrom(members.Where(userID.Eq(1)).Join(arel.On(roomID, top, key))),
		"append":      id.SelectFrom(ordered.Order(recent)),
		"replace":     id.SelectFrom(ordered.Reorder(recent)),
		"fallback":    id.SelectFrom(sqlcore.DefaultOrder(viewer.Query(), recent)),
		"explicit":    id.SelectFrom(sqlcore.DefaultOrder(ordered.Query(), recent)),
		"restored":    id.SelectFrom(sqlcore.DefaultOrder(ordered.Reorder().Query(), recent)),
		"by_room":     roomID.SelectFrom(groupable.GroupBy(roomID).Order(roomID.Asc())),
		"by_user":     userID.SelectFrom(groupable.GroupBy(userID).Order(userID.Asc())),
	}
	check := func(t *testing.T, pluck func(arel.Projection[int32]) ([]int32, error)) {
		for name, want := range membershipResults {
			rows, err := pluck(queries[name])
			if err != nil || !slices.Equal(rows, want) {
				t.Errorf("%s: %v (%v), want %v", name, rows, err, want)
			}
		}
	}
	t.Run("postgres", func(t *testing.T) {
		ctx := t.Context()
		db, err := testdb.Postgres(t).Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Release()
		if _, err := db.Exec(ctx, membershipSetup); err != nil {
			t.Fatal(err)
		}
		check(t, func(p arel.Projection[int32]) ([]int32, error) { return record.Pluck(ctx, pgdb.Wrap(db), p) })
	})
	t.Run("sqlite", func(t *testing.T) {
		ctx := t.Context()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(ctx, membershipSetup); err != nil {
			t.Fatal(err)
		}
		check(t, func(p arel.Projection[int32]) ([]int32, error) { return record.Pluck(ctx, sqlite.Wrap(db), p) })
	})
}
