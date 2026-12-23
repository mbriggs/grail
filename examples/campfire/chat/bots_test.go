package chat

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBotMessageCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, room, _ := webhookRoom(t, "")
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	bot, err := accounts.BotCredentials.Find(ctx, records, 3)
	if err != nil {
		t.Fatal(err)
	}
	target := BotMessage{Room: room, Key: bot.Key()}
	draft := Draft{Body: "Hello"}
	// Fail at commit, after the renderer and Cable have accepted the post.
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE delayed (missing INTEGER REFERENCES rooms(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER reject AFTER INSERT ON grail_cable_messages BEGIN INSERT INTO delayed VALUES(-1); END`); err != nil {
		t.Fatal(err)
	}
	var rendered int64
	render := func(p Post) ([]byte, error) {
		rendered = p.ID
		return []byte("append"), nil
	}
	var constraint interface{ Code() int }
	if id, err := target.Create(ctx, store, draft, render); !errors.As(err, &constraint) || constraint.Code() != 787 || id != 0 || rendered == 0 {
		t.Fatalf("failed commit returned ID %d after rendering %d: %v", id, rendered, err)
	}
	if exists, err := Messages.Exists(ctx, records); err != nil || exists {
		t.Fatal("failed post persisted", err)
	}
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER reject"); err != nil {
		t.Fatal(err)
	}
	rendered = 0
	if id, err := target.Create(ctx, store, draft, render); err != nil || id == 0 || id != rendered {
		t.Fatalf("retry returned ID %d after rendering %d: %v", id, rendered, err)
	}
}

func TestBotCredentials(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	edit := accounts.BotEdit{Name: new("Bender"), WebhookURL: "https://example.org/reply"}
	if err := accounts.CreateBot(ctx, records, 2, edit); !errors.Is(err, accounts.ErrForbidden) {
		t.Fatal("non-admin", err)
	}
	if err := accounts.CreateBot(ctx, records, 1, accounts.BotEdit{Name: new("Invalid"), WebhookURL: "file:///tmp"}); !errors.Is(err, accounts.ErrBot) {
		t.Fatal("invalid webhook", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO rooms(name,type,creator_id) VALUES('Private','Rooms::Closed',1);
 CREATE TRIGGER refuse BEFORE INSERT ON bot_credentials BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
		t.Fatal(err)
	}
	if err := accounts.CreateBot(ctx, records, 1, edit); err == nil {
		t.Fatal("credential fault ignored")
	}
	bots := accounts.Users.Where(accounts.Users.Role.Eq("bot"), accounts.Users.Status.Eq("active"))
	if exists, err := bots.Exists(ctx, records); err != nil || exists {
		t.Fatal("orphan bot", err)
	}
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER refuse"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.CreateBot(ctx, records, 1, edit); err != nil {
		t.Fatal(err)
	}
	bot, err := bots.First(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	membership := func(room int64, want bool) {
		t.Helper()
		if got, err := Member(ctx, records, bot.ID, room); err != nil || got != want {
			t.Fatalf("membership in %d: %t, %v", room, got, err)
		}
	}
	membership(1, true)
	membership(2, false)
	credential := func() accounts.BotCredential {
		t.Helper()
		c, err := accounts.BotCredentials.Find(ctx, records, bot.ID)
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
		got, err := accounts.AuthenticateBot(ctx, records, key)
		if got != want || want == 0 && !errors.Is(err, accounts.ErrUnauthorized) || want != 0 && err != nil {
			t.Fatalf("got bot %d, want %d, error %v", got, want, err)
		}
	}
	authenticate(first.Key(), bot.ID)
	// Simulate a status or role change with the credential still present.
	checkState := func(status, role string, want int64) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), "UPDATE users SET status=?,role=? WHERE id=?", status, role, bot.ID); err != nil {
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
	if err := accounts.ResetBotKey(ctx, records, 2, bot.ID); !errors.Is(err, accounts.ErrForbidden) {
		t.Fatal(err)
	}
	if err := accounts.DeactivateBot(ctx, store, 1, 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("human target", err)
	}
	if err := accounts.UpdateBot(ctx, records, 1, bot.ID, accounts.BotEdit{Name: new("New name"), Avatar: []byte("picture")}); err != nil {
		t.Fatal(err)
	}
	if avatar, err := accounts.Avatars.Find(ctx, records, bot.ID); err != nil || string(avatar.Data) != "picture" {
		t.Fatal("avatar", err)
	}
	if c := credential(); c.WebhookURL != "" || c.Token != first.Token {
		t.Fatal("update retained webhook or rotated key")
	}
	if err := accounts.ResetBotKey(ctx, records, 1, bot.ID); err != nil {
		t.Fatal(err)
	}
	authenticate(first.Key(), 0)
	second := credential()
	authenticate(second.Key(), bot.ID)
	if err := accounts.DeactivateBot(ctx, store, 1, bot.ID); err != nil {
		t.Fatal(err)
	}
	authenticate(second.Key(), 0)
	membership(1, false)
	if _, err := accounts.BotCredentials.Find(ctx, records, bot.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("credential retained", err)
	}
	if err := accounts.ResetBotKey(ctx, records, 1, bot.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("reset after deactivation", err)
	}
}

// The controller's administrator filter can run before a concurrent demotion.
// Each query returning secrets must independently enforce the current role.
func TestBotDirectory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if err := accounts.CreateBot(ctx, records, 1, accounts.BotEdit{Name: new("Solo"), WebhookURL: "https://example.org/private"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=3"); err != nil {
		t.Fatal(err)
	}
	bots, err := accounts.BotDirectory(ctx, records, 1)
	if err != nil || len(bots) != 1 || len(bots[0].Rooms) != 0 || bots[0].Name != "Solo" {
		t.Fatal("missing bot without rooms", err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET role='member' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if got, err := accounts.BotDirectory(ctx, records, 1); err != nil || len(got) != 0 {
		t.Fatal("demoted administrator read bot keys", err)
	}
	if _, err := accounts.BotForEdit(ctx, records, 1, bots[0].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("demoted administrator read webhook", err)
	}
}
