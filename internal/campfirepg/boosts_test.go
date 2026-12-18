package main

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/record"
)

func TestBoosts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	ada, join := installed(t, db)
	bea := newBrowser(web.Routes(db))
	expect(t, bea.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, bea.request(join, data, nil), 302, "/")
	expect(t, bea.request("/rooms/1", nil, nil), 200, "")
	const path = "/rooms/1/messages/1/boosts"
	for _, body := range []string{"First", "Other"} {
		expect(t, ada.request("/rooms/1/messages", url.Values{"message[body]": {body}}, nil), 302, "/rooms/1")
	}
	original, err := chat.Messages.Find(ctx, db, 1)
	check(t, err)
	for _, invalid := range []string{"", " \n", "\xff", "a\x00b", strings.Repeat("x", 17)} {
		expect(t, bea.request(path, url.Values{"boost[content]": {invalid}}, nil), 422, "")
	}
	boost := url.Values{"boost[content]": {"<b>hi</b>"}, "boost[booster_id]": {"1"}, "boost[message_id]": {"2"}}
	expect(t, bea.request(path, boost, nil), 204, "")
	expect(t, bea.request(path, boost, nil), 204, "")
	first, err := (chat.User{ID: 1}).MessageIn(ctx, db, 1, 1)
	check(t, err)
	if !first.UpdatedAt.After(original.UpdatedAt) || len(first.Boosts) != 2 || first.Boosts[0].ID != 1 || first.Boosts[1].ID != 2 || first.Boosts[0].Booster.Name != "Bea" {
		t.Fatal(first)
	}
	body := ada.request("/rooms/1/@1", nil, nil).Body.String()
	if strings.Count(body, "&lt;b&gt;hi&lt;/b&gt;") != 2 {
		t.Fatal("missing escaped boosts")
	}
	remove := url.Values{"_method": {"DELETE"}}
	expect(t, ada.request(path+"/1", remove, nil), 404, "")
	expect(t, bea.request("/rooms/1/messages/2/boosts/1", remove, nil), 404, "")
	expect(t, bea.request(path+"/1", remove, nil), 204, "")
	expect(t, bea.request(path+"/1", remove, nil), 404, "")
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=2 AND room_id=1")
	check(t, err)
	expect(t, bea.request(path, boost, nil), 404, "")
	expect(t, bea.request(path+"/2", remove, nil), 404, "")
	expect(t, ada.request("/rooms/1/messages/1", remove, nil), 302, "/rooms/1")
	n, err := chat.Boosts.Count(ctx, db)
	check(t, err)
	if n != 0 {
		t.Fatal("orphaned boosts", n)
	}
}

func TestBoostCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := database(t)
	installed(t, db)
	user := chat.User{ID: 1}
	_, err := user.Post(ctx, db, 1, chat.Post{Body: "hello"})
	check(t, err)
	log := cable.Postgres{DB: db}
	rollback := errors.New("rollback")
	for _, commit := range []bool{false, true} {
		err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
			for _, value := range []string{"👍", "🎉"} {
				if err := user.BoostMessage(ctx, tx, 1, 1, value); err != nil {
					return err
				}
			}
			if !commit {
				return rollback
			}
			return nil
		})
		if !commit && !errors.Is(err, rollback) || commit && err != nil {
			t.Fatal(err)
		}
		events, err := log.Read(ctx, "messages:1", 1, 10)
		check(t, err)
		n, err := chat.Boosts.Count(ctx, db)
		check(t, err)
		if !commit && (len(events) != 0 || n != 0) || commit && (len(events) != 1 || n != 2 || !strings.Contains(string(events[0].Payload), "replace")) {
			t.Fatal(commit, events, n)
		}
	}
}
