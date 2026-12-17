package domain

import (
	"database/sql"
	"errors"
	"testing"
)

func TestBotCredentials(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	edit := BotEdit{Name: "Bender", WebhookURL: "https://example.org/reply"}
	if err := CreateBot(ctx, db, 2, edit); !errors.Is(err, ErrForbidden) {
		t.Fatal("non-admin", err)
	}
	if err := CreateBot(ctx, db, 1, BotEdit{Name: "Invalid", WebhookURL: "file:///tmp"}); !errors.Is(err, ErrBot) {
		t.Fatal("invalid webhook", err)
	}
	if _, err := db.Exec(`INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Closed',1);
 CREATE TRIGGER refuse BEFORE INSERT ON bot_credentials BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
		t.Fatal(err)
	}
	if err := CreateBot(ctx, db, 1, edit); err == nil {
		t.Fatal("credential fault ignored")
	}
	if exists, err := activeBots().Exists(ctx, db); err != nil || exists {
		t.Fatal("orphan bot", err)
	}
	if _, err := db.Exec("DROP TRIGGER refuse"); err != nil {
		t.Fatal(err)
	}
	if err := CreateBot(ctx, db, 1, edit); err != nil {
		t.Fatal(err)
	}
	bot, err := activeBots().First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	membership := func(room int64, want bool) {
		t.Helper()
		if got, err := Member(ctx, db, bot.ID, room); err != nil || got != want {
			t.Fatalf("membership in %d: %t, %v", room, got, err)
		}
	}
	membership(1, true)
	membership(2, false)
	credential := func() BotCredential {
		t.Helper()
		c, err := BotCredentials.Find(ctx, db, bot.ID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := credential()
	if first.WebhookURL != edit.WebhookURL {
		t.Fatal("missing webhook")
	}
	authenticate := func(key string, want int64) {
		t.Helper()
		got, err := AuthenticateBot(ctx, db, key)
		if got != want || want == 0 && !errors.Is(err, ErrUnauthorized) || want != 0 && err != nil {
			t.Fatalf("got bot %d, want %d, error %v", got, want, err)
		}
	}
	authenticate(first.Key(), bot.ID)
	// Simulate a status or role change with the credential still present.
	checkState := func(status, role string, want int64) {
		t.Helper()
		if _, err := db.Exec("UPDATE users SET status=?,role=? WHERE id=?", status, role, bot.ID); err != nil {
			t.Fatal(err)
		}
		authenticate(first.Key(), want)
	}
	checkState("banned", "bot", 0)
	checkState("active", "member", 0)
	checkState("active", "bot", bot.ID)
	for _, key := range []string{"", "3", "3-", "3--anything", "2-" + first.Token, first.Key() + "-extra"} {
		authenticate(key, 0)
	}
	if err := ResetBotKey(ctx, db, 2, bot.ID); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if err := DeactivateBot(ctx, db, 1, 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("human target", err)
	}
	if err := UpdateBot(ctx, db, 1, bot.ID, BotEdit{Name: "New name", Avatar: []byte("picture")}); err != nil {
		t.Fatal(err)
	}
	if avatar, err := Avatars.Find(ctx, db, bot.ID); err != nil || string(avatar.Data) != "picture" {
		t.Fatal("avatar", err)
	}
	if c := credential(); c.WebhookURL != "" || c.Token != first.Token {
		t.Fatal("update retained webhook or rotated key")
	}
	if err := ResetBotKey(ctx, db, 1, bot.ID); err != nil {
		t.Fatal(err)
	}
	authenticate(first.Key(), 0)
	second := credential()
	authenticate(second.Key(), bot.ID)
	if err := DeactivateBot(ctx, db, 1, bot.ID); err != nil {
		t.Fatal(err)
	}
	authenticate(second.Key(), 0)
	membership(1, false)
	if _, err := BotCredentials.Find(ctx, db, bot.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("credential retained", err)
	}
	if err := ResetBotKey(ctx, db, 1, bot.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("reset after deactivation", err)
	}
}

// The controller's administrator filter can run before a concurrent demotion.
// Each query returning secrets must independently enforce the current role.
func TestBotDirectory(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	if err := CreateBot(ctx, db, 1, BotEdit{Name: "Solo", WebhookURL: "https://example.org/private"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=3"); err != nil {
		t.Fatal(err)
	}
	bots, err := BotDirectory(ctx, db, 1)
	if err != nil || len(bots) != 1 || len(bots[0].Rooms) != 0 || bots[0].Name != "Solo" {
		t.Fatal("missing bot without rooms", err)
	}
	if _, err := db.Exec("UPDATE users SET role='member' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if got, err := BotDirectory(ctx, db, 1); err != nil || len(got) != 0 {
		t.Fatal("demoted administrator read bot keys", err)
	}
	if _, _, err := BotForEdit(ctx, db, 1, bots[0].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("demoted administrator read webhook", err)
	}
}
