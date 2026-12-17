package domain_test

import (
	"os"
	"sync"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/testdb"
)

func TestDirectRoomRace(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	db.SetMaxOpenConns(12)
	ctx := t.Context()
	if _, err := domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	invite, err := domain.Invitations.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	var links domain.InvitationsByMail
	for _, name := range []string{"pat", "grace"} {
		if _, err := links.Join(ctx, db, invite.Code, "", domain.Registration{Name: name, Email: name + "@example.org", Password: "secret123456"}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 12 {
		user := int64(i%2 + 1)
		wg.Go(func() {
			<-start
			change := domain.RoomChange{Type: domain.Direct, Users: []int64{3 - user}}
			room, err := change.Save(ctx, db, user, 0)
			if err != nil || room.ID != 2 {
				t.Errorf("room %d: %v", room.ID, err)
			}
		})
	}
	close(start)
	wg.Wait()
	for i, participants := range [][]int64{{2, 3}, {3}, {2, 2, 1}} {
		change := domain.RoomChange{Type: domain.Direct, Users: participants}
		room, err := change.Save(ctx, db, 1, 0)
		if err != nil || room.ID != []int64{3, 4, 2}[i] {
			t.Fatalf("%v: room %d: %v", participants, room.ID, err)
		}
	}
}

func TestDirectNames(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	ctx := t.Context()
	if _, err := domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users(name,password_digest) VALUES('Grace','x'),('Pat','x'),('Chris','x')"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"Ada", "Grace", "Grace and Pat", "Grace, Pat, and Chris"} {
		room, err := (domain.RoomChange{Type: domain.Direct, Users: []int64{2, 3, 4}[:i]}).Save(ctx, db, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		profile, err := domain.ProfileFor(ctx, db, 1)
		if err != nil || len(profile.Directs) != i+1 || profile.Directs[i].ID != room.ID || profile.Directs[i].Name != want {
			t.Fatal(want, profile.Directs, err)
		}
	}
}

func TestSidebarParticipants(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	ctx := t.Context()
	if _, err := domain.SetUp(ctx, db, domain.Registration{Name: "Viewer One", Email: "viewer@example.org", Password: "secret123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users(name,password_digest) VALUES('Mary Ann Lee X','x'),('Давид','x'),('John','x'),('Jill','x'),('Bobby','x')"); err != nil {
		t.Fatal(err)
	}
	ids := []int64{2, 3, 4, 5, 6}
	labels := []string{"Viewer", "Mary", "MAL+Д", "MAL, Д, and J", "MAL, Д, J, and J", "MAL, Д, J, J, and B"}
	rooms := map[int64]int{}
	for n := range labels {
		room, err := (domain.RoomChange{Type: domain.Direct, Users: ids[:n]}).Save(ctx, db, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		rooms[room.ID] = n
	}
	sidebar, err := domain.SidebarFor(ctx, db, 1)
	if err != nil || len(sidebar.Directs) != len(labels) {
		t.Fatal(sidebar, err)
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
			}
			if p.ID != want || p.AvatarPath == "" {
				t.Fatalf("group of %d: portrait %d = %+v", n, i, p)
			}
		}
	}
}
