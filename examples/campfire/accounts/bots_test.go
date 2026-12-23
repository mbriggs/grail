package accounts

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestSharedRoomScope(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	if err := CreateBot(ctx, records, 1, BotEdit{Name: new("Bender")}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO rooms(name,type,creator_id) VALUES
 ('Private','Rooms::Direct',1),('zulu','Rooms::Closed',1),('ALPHA','Rooms::Open',1);
 INSERT INTO memberships(room_id,user_id) VALUES (2,3),(3,3),(4,3),(3,2)`); err != nil {
		t.Fatal(err)
	}
	if n, err := SharedRooms.Count(ctx, records); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	bots, err := BotDirectory(ctx, records, 1)
	want := []BotRoom{{ID: 1, Name: "All Talk"}, {ID: 4, Name: "ALPHA"}, {ID: 3, Name: "zulu"}}
	if err != nil || len(bots) != 1 {
		t.Fatal(len(bots), err)
	}
	if !slices.Equal(bots[0].Rooms, want) {
		t.Fatalf("bot rooms %v, want %v", bots[0].Rooms, want)
	}
	if err := DeactivateBot(ctx, events.Store{DB: records}, 1, 3); err != nil {
		t.Fatal(err)
	}
	var remaining string
	if err := db.QueryRowContext(t.Context(), `SELECT group_concat(room_id||':'||user_id ORDER BY room_id,user_id) FROM memberships`).Scan(&remaining); err != nil || remaining != "1:1,1:2,2:3,3:2" {
		t.Fatal(remaining, err)
	}
	plan := testdb.SQLiteReadPlan(t, db, func(reader sqlite.DB) error {
		return botDirectory(ctx, sqlite.Wrap(reader), 1, func(botDirectoryRow) error { return nil })
	})
	if !strings.Contains(plan, "memberships_user (user_id=?)") {
		t.Fatal(plan)
	}
}

func TestBotBlankWebhook(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	if err := CreateBot(ctx, records, 1, BotEdit{}); !errors.Is(err, ErrBot) {
		t.Fatalf("missing name on creation: %v", err)
	}
	if err := CreateBot(ctx, records, 1, BotEdit{Name: new("Helper"), WebhookURL: "  "}); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		edit, err := BotForEdit(ctx, records, 1, 3)
		if err != nil || edit.Name != "Helper" || edit.WebhookURL != want {
			t.Fatalf("got %q, %q, %v, want Helper and %q", edit.Name, edit.WebhookURL, err, want)
		}
	}
	check("")
	update := func(value, want string) {
		t.Helper()
		if err := UpdateBot(ctx, records, 1, 3, BotEdit{WebhookURL: value}); err != nil {
			t.Fatal(err)
		}
		check(want)
	}
	const url = "https://example.org/hook"
	for _, blank := range []string{"", "  ", "\t", "\u00a0"} {
		update(url, url)
		update(blank, "")
	}
}
