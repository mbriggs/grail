package domain

import "testing"

func TestDirectLookup(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	create := func(kind string, users ...int64) Room {
		t.Helper()
		r, err := (RoomChange{Type: kind, Name: "Discussion", Users: users}).Save(ctx, db, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	checkMembers := func(kind, want string) Room {
		t.Helper()
		room := create(kind, 1, 2)
		members, err := Memberships.Where(Memberships.RoomID.Eq(room.ID)).All(ctx, db)
		if err != nil || len(members) != 2 {
			t.Fatal(len(members), err)
		}
		for _, member := range members {
			if member.Involvement != want {
				t.Fatalf("%s membership: %s", kind, member.Involvement)
			}
		}
		return room
	}
	checkMembers(Closed, "mentions")
	room := checkMembers(Direct, "everything")
	check := func() {
		t.Helper()
		probe := &historyProbe{DB: db}
		got, err := directFor(ctx, probe, 2, []int64{2, 1, 1})
		if err != nil || got.ID != room.ID || probe.reads != 1 {
			t.Fatal(got.ID, probe.reads, err)
		}
	}
	check()
	for i := range 5 {
		id := int64(i + 3)
		if _, err := db.Exec("INSERT INTO users(id,name,password_digest) VALUES(?,'Other','x')", id); err != nil {
			t.Fatal(err)
		}
		create(Direct, 2, id)
	}
	check()
}
