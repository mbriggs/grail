package chat_test

import (
	"sync"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestDirectRoomRace(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(12)
	ctx := t.Context()
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	invite, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	var links accounts.MailLinks
	for _, name := range []string{"pat", "grace"} {
		if _, err := links.Join(ctx, records, invite.Code, "", accounts.Registration{Name: name, Email: name + "@example.org", Password: "secret123456"}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 12 {
		user := int64(i%2 + 1)
		wg.Go(func() {
			<-start
			change := chat.RoomChange{Type: chat.Direct, Users: []int64{3 - user}}
			room, err := change.Save(ctx, store, user, 0)
			if err != nil || room.ID != 2 {
				t.Errorf("room %d: %v", room.ID, err)
			}
		})
	}
	close(start)
	wg.Wait()
	if n, err := chat.Rooms.Where(chat.Rooms.Type.Eq(chat.Direct)).Count(ctx, records); err != nil || n != 1 {
		t.Fatalf("concurrent opens created %d direct rooms, want one: %v", n, err)
	}
	for i, participants := range [][]int64{{2, 3}, {3}, {2, 2, 1}} {
		change := chat.RoomChange{Type: chat.Direct, Users: participants}
		room, err := change.Save(ctx, store, 1, 0)
		if err != nil || room.ID != []int64{3, 4, 2}[i] {
			t.Fatalf("%v: room %d: %v", participants, room.ID, err)
		}
	}
}

func TestDirectNames(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO users(name,password_digest) VALUES('Grace','x'),('Pat','x'),('Chris','x')"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"Ada", "Grace", "Grace and Pat", "Grace, Pat, and Chris"} {
		room, err := (chat.RoomChange{Type: chat.Direct, Users: []int64{2, 3, 4}[:i]}).Save(ctx, events.Store{DB: records}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		profile, err := chat.RoomsForProfile(ctx, records, 1)
		if err != nil || len(profile.Directs) != i+1 || profile.Directs[i].ID != room.ID || profile.Directs[i].Name != want {
			t.Fatal(want, profile.Directs, err)
		}
	}
}

func TestSidebarParticipants(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Viewer One", Email: "viewer@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO users(name,password_digest) VALUES('Mary Ann Lee X','x'),('Давид','x'),('John','x'),('Jill','x'),('Bobby','x'),('ǆuro ßeta','x')"); err != nil {
		t.Fatal(err)
	}
	ids := []int64{2, 3, 4, 5, 6, 7}
	labels := []string{"Viewer", "Mary", "MAL+Д", "MAL, Д, and J", "MAL, Д, J, and J", "MAL, Д, J, J, and B", "MAL, Д, J, J, B, and ǅSs"}
	rooms := map[int64]int{}
	for n := range labels {
		room, err := (chat.RoomChange{Type: chat.Direct, Users: ids[:n]}).Save(ctx, events.Store{DB: records}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		rooms[room.ID] = n
	}
	sidebar, err := chat.SidebarFor(ctx, records, 1)
	if err != nil || len(sidebar.Directs) != len(labels) {
		t.Fatal(sidebar, err)
	}
	for _, p := range sidebar.Pings {
		if p.ID == 1 {
			t.Fatal("viewer appeared in ping suggestions")
		}
	}
	for _, room := range sidebar.Directs {
		n := rooms[room.ID]
		if room.Label() != labels[n] || len(room.Portraits()) != min(4, max(1, n)) {
			t.Fatalf("group of %d: %q, %d portraits", n, room.Label(), len(room.Portraits()))
		}
		for i, p := range room.Portraits() {
			want := ids[i]
			if n == 0 {
				want = 1
				if p.AvatarPath != sidebar.AvatarPath {
					t.Fatal("self ping and settings show different portraits")
				}
			}
			if p.ID != want || p.AvatarPath == "" {
				t.Fatalf("group of %d: portrait %d = %+v", n, i, p)
			}
		}
	}
}
