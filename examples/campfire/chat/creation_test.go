package chat

import (
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestMessageCreation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(2,'device','key','auth','agent',1,1)`)
	post := func(handle record.DB) error {
		d := Draft{Body: "<p>Fish &amp; chips 🌍</p>", File: upload("menu.txt", []byte("today"))}
		_, err := d.Publish(ctx, events.Store{DB: handle}, 1, 1, func(Post) ([]byte, error) { return []byte("append"), nil })
		return err
	}
	check := func(handle record.DB, n int) {
		t.Helper()
		var got [8]int
		err := record.ScanRow(ctx, handle, `SELECT
 (SELECT count(*) FROM messages),
 (SELECT count(*) FROM message_files),
 (SELECT count(*) FROM message_file_parts),
 (SELECT count(*) FROM message_search_index WHERE body='Fish & chips 🌍'),
 (SELECT messages_count FROM rooms WHERE id=1),
 (SELECT count(unread_at) FROM memberships),
 (SELECT count(*) FROM grail_jobs_pending),
 (SELECT count(*) FROM grail_cable_messages)`, nil,
			&got[0], &got[1], &got[2], &got[3], &got[4], &got[5], &got[6], &got[7])
		if err != nil || got != [8]int{n, n, n, n, n, n, n, 2 * n} {
			t.Fatalf("after %d posts got %v: %v", n, got, err)
		}
	}
	exec("ALTER TABLE message_search_index RENAME TO offline")
	if err := post(records); err == nil || !strings.Contains(err.Error(), "message_search_index") {
		t.Fatal("missing index", err)
	}
	exec("ALTER TABLE offline RENAME TO message_search_index")
	check(records, 0)
	exec("CREATE TRIGGER reject BEFORE UPDATE OF unread_at ON memberships BEGIN SELECT raise(ABORT,'unread offline'); END")
	// A caller may recover from a failed post and commit other work.
	if err := records.Transaction(ctx, func(tx record.Tx) error {
		if err := post(tx); err == nil || !strings.Contains(err.Error(), "unread offline") {
			t.Fatal("unread update", err)
		}
		check(tx, 0)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	exec("DROP TRIGGER reject")
	check(records, 0)
	// The sidebar refresh shares the post transaction. A retry must
	// start without a message, unread timestamp or delivery to duplicate.
	exec(`CREATE TRIGGER reject_sidebar BEFORE INSERT ON grail_cable_messages
 WHEN NEW.topic='user:2:rooms' BEGIN SELECT raise(ABORT,'sidebar offline'); END`)
	if err := post(records); err == nil || !strings.Contains(err.Error(), "sidebar offline") {
		t.Fatal("sidebar refresh", err)
	}
	check(records, 0)
	exec("DROP TRIGGER reject_sidebar")
	db.SetMaxOpenConns(2)
	abort := errors.New("outer rollback")
	err := records.Transaction(ctx, func(tx record.Tx) error {
		if err := post(tx); err != nil {
			return err
		}
		check(tx, 1)
		ref := MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
		name, file, err := ref.Attachment("").File(ctx, tx)
		if err != nil || name != "menu.txt" {
			t.Fatal(name, err)
		}
		if body, err := io.ReadAll(file); err != nil || string(body) != "today" {
			t.Fatal(string(body), err)
		}
		check(records, 0)
		if _, _, err := ref.Attachment("").File(ctx, records); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("uncommitted file visible", err)
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check(records, 0)
	if err := post(records); err != nil {
		t.Fatal(err)
	}
	check(records, 1)
}
