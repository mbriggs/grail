package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type roomOperation struct {
	command string
	actor   int64
}

type roomModel struct {
	seen            map[string]bool
	name, access    string
	position        int64
	removals        int
	granted, banned bool
}

// Ada administers the room. Grace's membership can survive a ban but a
// revoked grant must never come back with its old identity. Check the same
// committed history through the application, the job queue and the cable log.
func TestRoomSchedule(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	seeds, err := sim.Seeds()
	if err != nil {
		t.Fatal(err)
	}
	command, err := accounts.RemoteUser(2).DisconnectCommand(false)
	if err != nil {
		t.Fatal(err)
	}
	replay := func(ops []roomOperation) (string, error) {
		if _, resetErr := db.ExecContext(ctx, `DELETE FROM grail_jobs_pending;
 UPDATE users SET status='active' WHERE id=2;
 UPDATE rooms SET name='Original',type='Rooms::Closed',creator_id=1 WHERE id=1;
 DELETE FROM memberships WHERE room_id=1 AND user_id=2;
 INSERT INTO memberships(room_id,user_id) VALUES (1,2);`); resetErr != nil {
			return "reset", resetErr
		}
		log := cable.Log{DB: records}
		head, headErr := log.Head(ctx, command.Topic)
		if headErr != nil {
			return "head", headErr
		}
		member, readErr := Memberships.Find(ctx, records, 1, 2)
		if readErr != nil {
			return "initial membership", readErr
		}
		model := roomModel{name: "Original", granted: true, position: head, access: member.AccessID, seen: map[string]bool{member.AccessID: true}}
		for step, op := range ops {
			payload, applyErr := model.apply(ctx, db, step, op)
			if applyErr != nil {
				return "operation " + op.command, fmt.Errorf("step %d %+v: %w", step, op, applyErr)
			}
			if kind, checkErr := model.check(ctx, db, command.Topic, payload); checkErr != nil {
				return kind, fmt.Errorf("step %d %+v: %w", step, op, checkErr)
			}
		}
		return "", nil
	}
	if kind, failure := replay([]roomOperation{
		{"abort", 1}, {"ban", 1}, {"grant", 1}, {"unban", 1}, {"revoke", 1}, {"grant", 2}, {"grant", 1},
	}); failure != nil {
		t.Fatalf("room %s: %v", kind, failure)
	}
	commands := []string{"grant", "revoke", "abort", "ban", "unban"}
	for _, seed := range seeds {
		ops := sim.ModelSchedule(seed, 50, func(r *rand.Rand) roomOperation {
			actor := int64(1)
			if r.IntN(4) == 0 {
				actor = 2
			}
			return roomOperation{commands[r.IntN(len(commands))], actor}
		})
		if failure := sim.Check(seed, ops, replay); failure != nil {
			t.Fatal(failure)
		}
	}
}

func (m *roomModel) apply(ctx context.Context, db *sql.DB, step int, op roomOperation) (string, error) {
	store := events.Store{DB: sqlite.Wrap(db)}
	if op.command == "ban" || op.command == "unban" {
		ban := op.command == "ban"
		err := accounts.SetBan(ctx, store, op.actor, 2, ban)
		if op.actor == 2 {
			return "", roomResult(err, accounts.ErrForbidden)
		}
		if err != nil {
			return "", err
		}
		m.banned = ban
		if ban {
			m.removals++
			return `{"type":"disconnect","reconnect":false}`, nil
		}
		return "", nil
	}
	grant := op.command == "grant"
	change := RoomChange{Name: fmt.Sprintf("Room %d", step), Type: Closed, Users: []int64{1}}
	if grant {
		change.Users = append(change.Users, 2)
	}
	abort := errors.New("undo room edit")
	var want error
	switch {
	case op.actor == 2 && (!m.granted || m.banned):
		want = sql.ErrNoRows
	case op.actor == 2:
		want = accounts.ErrForbidden
	case grant && m.banned:
		want = ErrRoomInput
	case op.command == "abort":
		want = abort
	}
	var err error
	if op.command == "abort" {
		err = store.DB.Transaction(ctx, func(tx record.Tx) error {
			if _, saveErr := change.Save(ctx, events.Store{DB: tx}, op.actor, 1); saveErr != nil {
				return saveErr
			}
			return abort
		})
	} else {
		_, err = change.Save(ctx, store, op.actor, 1)
	}
	if want != nil {
		return "", roomResult(err, want)
	}
	if err != nil {
		return "", err
	}
	revoked := m.granted && !grant
	m.name, m.granted = change.Name, grant
	if revoked {
		m.access = ""
		return `{"type":"disconnect","reconnect":true}`, nil
	}
	return "", nil
}

func roomResult(got, want error) error {
	if errtree.Only(got, want) {
		return nil
	}
	return fmt.Errorf("got %s, want %s", fmt.Sprint(got), fmt.Sprint(want))
}

func (m *roomModel) check(ctx context.Context, db *sql.DB, topic, payload string) (string, error) {
	records := sqlite.Wrap(db)
	var name, access string
	var removals int
	var banned bool
	err := db.QueryRowContext(ctx, `SELECT name,coalesce((SELECT access_id FROM memberships WHERE room_id=1 AND user_id=2),''),
 (SELECT count(*) FROM grail_jobs_pending WHERE queue='users.remove_banned_content'),
 (SELECT status='banned' FROM users WHERE id=2) FROM rooms WHERE id=1`).Scan(&name, &access, &removals, &banned)
	if err != nil {
		return "read", err
	}
	if banned != m.banned {
		return "ban", fmt.Errorf("banned %t, want %t", banned, m.banned)
	}
	if name != m.name || removals != m.removals || (access != "") != m.granted {
		return "persistence", fmt.Errorf("name %q, removals %d, member %t, want %q, %d, %t", name, removals, access != "", m.name, m.removals, m.granted)
	}
	if access != m.access {
		if m.access != "" || m.seen[access] {
			return "identity", errors.New("replaced or reused an existing grant")
		}
		m.access = access
		m.seen[access] = true
	}
	visible, err := Member(ctx, records, 2, 1)
	if err != nil {
		return "membership", err
	}
	if visible != (m.granted && !m.banned) {
		return "visibility", fmt.Errorf("visible %t while granted %t and banned %t", visible, m.granted, m.banned)
	}
	messages, err := (cable.Log{DB: records}).Read(ctx, topic, m.position, 2)
	if err != nil {
		return "read cable", err
	}
	if payload == "" && len(messages) == 0 {
		return "", nil
	}
	if payload == "" || len(messages) != 1 || messages[0].Position != m.position+1 || string(messages[0].Payload) != payload {
		return "disconnect", fmt.Errorf("after %d got %v, want %q", m.position, messages, payload)
	}
	m.position++
	return "", nil
}
