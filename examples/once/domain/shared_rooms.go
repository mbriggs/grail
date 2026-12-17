package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
)

const (
	Open   = "Rooms::Open"
	Closed = "Rooms::Closed"
	Direct = "Rooms::Direct"
)

var ErrRoomInput = errors.New("invalid room name or members")

func DirectoryTopic(user int64) string { return fmt.Sprintf("user:%d:rooms", user) }

// A direct room has a different display name for each participant.
const roomTitle = `
 CASE WHEN r.type='Rooms::Direct' THEN coalesce(
   (SELECT group_concat(name, CASE WHEN following IS NOT NULL THEN ', ' WHEN pos = 2 THEN ' and ' ELSE ', and ' END)
    FROM (SELECT u.name, row_number() OVER members AS pos, lead(other.user_id) OVER members AS following
          FROM memberships other JOIN users u ON other.user_id=u.id
          WHERE other.room_id=r.id AND other.user_id<>viewer.id
          WINDOW members AS (ORDER BY other.user_id) ORDER BY other.user_id)), viewer.name)
 ELSE r.name END`

type DirectoryEntry struct {
	Room
	Mode   string
	Unread bool
}

func (r DirectoryEntry) Hidden() bool { return r.Mode == "invisible" }

func (r DirectoryEntry) Involvement() Involvement {
	return Involvement{RoomID: r.ID, Mode: r.Mode, Direct: r.Type == Direct}
}

const directorySQL = `SELECT r.id,` + roomTitle + `, r.type,m.involvement,m.unread_at IS NOT NULL` + roomAccess
const roomAccess = `
 FROM rooms r JOIN memberships m ON m.room_id=r.id
 JOIN users viewer ON viewer.id=m.user_id WHERE viewer.id=? AND viewer.status='active'`

func Directory(ctx context.Context, db *sql.DB, user int64) ([]DirectoryEntry, error) {
	return directory(ctx, db, user, ` ORDER BY
 r.type='Rooms::Direct' DESC,
 CASE WHEN r.type='Rooms::Direct' THEN r.updated_at END DESC,
 lower(r.name),r.id`)
}

func directory(ctx context.Context, db *sql.DB, user int64, order string) ([]DirectoryEntry, error) {
	rows, err := db.QueryContext(ctx, directorySQL+order, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rooms []DirectoryEntry
	for rows.Next() {
		var r DirectoryEntry
		if err := rows.Scan(&r.ID, &r.Name, &r.Type, &r.Mode, &r.Unread); err != nil {
			return nil, err
		}
		rooms = append(rooms, r)
	}
	return rooms, rows.Err()
}

func CanCreateRoom(ctx context.Context, db sqlite.DB, user int64) (bool, error) {
	account, err := Accounts.Find(ctx, db, 1)
	if err != nil {
		return false, err
	}
	actor, err := activePeople().Where(Users.ID.Eq(user)).First(ctx, db)
	return actor.Role == "administrator" || !account.RestrictRoomCreation, err
}

func SharedRoom(ctx context.Context, db sqlite.DB, user, id int64) (Room, error) {
	member, err := Memberships.Find(ctx, db, id, user)
	if err != nil {
		return Room{}, err
	}
	return Rooms.Where(Rooms.Type.In(Open, Closed), Rooms.ID.Eq(member.RoomID)).First(ctx, db)
}

type RoomChange struct {
	Type, Name string
	Users      []int64
}

func (change RoomChange) Save(ctx context.Context, db *sql.DB, user, id int64) (Room, error) {
	if change.Type == Direct {
		if id != 0 {
			return Room{}, ErrRoomInput
		}
		change.Users = append(slices.Clone(change.Users), user)
		change.Name = "Direct conversation"
	} else if (change.Type != Open && change.Type != Closed) || strings.TrimSpace(change.Name) == "" {
		return Room{}, ErrRoomInput
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (Room, error) {
		if change.Type == Direct {
			existing, err := directFor(ctx, tx, user, change.Users)
			if !errors.Is(err, sql.ErrNoRows) {
				return existing, err
			}
		}
		room, err := change.write(ctx, tx, user, id)
		if err != nil {
			return Room{}, err
		}
		return room, change.revise(ctx, tx, room.ID)
	})
}

// The immediate transaction serializes simultaneous requests for the same set.
func directFor(ctx context.Context, tx *sqlite.Tx, user int64, ids []int64) (Room, error) {
	members, err := json.Marshal(ids)
	if err != nil {
		return Room{}, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `WITH wanted AS (SELECT DISTINCT value FROM json_each(?))
 SELECT r.id FROM rooms r JOIN memberships m ON m.room_id=r.id
 WHERE r.type='Rooms::Direct' AND r.id IN (SELECT room_id FROM memberships WHERE user_id=?)
 GROUP BY r.id HAVING count(*)=(SELECT count(*) FROM wanted)
 AND count(*) FILTER (WHERE m.user_id IN (SELECT value FROM wanted))=count(*) LIMIT 1`, string(members), user).Scan(&id)
	if err != nil {
		return Room{}, err
	}
	return Rooms.Find(ctx, tx, id)
}

func (change RoomChange) write(ctx context.Context, tx *sqlite.Tx, user, id int64) (Room, error) {
	if id == 0 {
		if change.Type != Direct {
			ok, err := CanCreateRoom(ctx, tx, user)
			if err != nil {
				return Room{}, err
			}
			if !ok {
				return Room{}, ErrForbidden
			}
		}
		return Rooms.Create(ctx, tx, Rooms.Type.Set(change.Type), Rooms.Name.Set(change.Name), Rooms.CreatorID.Set(user), Rooms.UpdatedAt.Set(time.Now().UnixMicro()))
	}
	room, allowed, err := RoomForEdit(ctx, tx, user, id, change.Type)
	if err != nil {
		return Room{}, err
	}
	if !allowed {
		return Room{}, ErrForbidden
	}
	room.Name, room.Type = change.Name, change.Type
	n, err := Rooms.Where(Rooms.ID.Eq(id), Rooms.Type.In(Open, Closed)).UpdateAll(ctx, tx, Rooms.Type.Set(room.Type), Rooms.Name.Set(room.Name))
	if err == nil && n != 1 {
		return Room{}, sql.ErrNoRows
	}
	return room, err
}

func (change RoomChange) revise(ctx context.Context, tx *sqlite.Tx, id int64) error {
	before, err := Memberships.Where(Memberships.RoomID.Eq(id)).All(ctx, tx)
	if err != nil {
		return err
	}
	if err := change.applyMembers(ctx, tx, id); err != nil {
		return err
	}
	after, err := Memberships.Where(Memberships.RoomID.Eq(id)).All(ctx, tx)
	if err != nil {
		return err
	}
	if change.Type != Open {
		wanted := slices.Clone(change.Users)
		slices.Sort(wanted)
		if len(after) == 0 || len(after) != len(slices.Compact(wanted)) {
			return ErrRoomInput
		}
	}
	return refreshDirectories(ctx, tx, before, after)
}

func refreshDirectories(ctx context.Context, tx *sqlite.Tx, before, after []Membership) error {
	// Only notify former and current members. The payload carries no room data.
	users := map[int64]bool{}
	for _, m := range before {
		users[m.UserID] = true
	}
	for _, m := range after {
		users[m.UserID] = true
	}
	batch := make([]cable.Broadcast, 0, len(users))
	for user := range users {
		batch = append(batch, cable.Broadcast{Topic: DirectoryTopic(user), Payload: []byte("refresh")})
	}
	return (cable.SQLite{DB: tx}).BroadcastBatch(ctx, batch)
}

func (r Room) Shared() bool { return r.Type == Open || r.Type == Closed }

func (change RoomChange) applyMembers(ctx context.Context, tx *sqlite.Tx, id int64) error {
	members, err := json.Marshal(change.Users)
	if err != nil {
		return err
	}
	involvement := "mentions"
	if change.Type == Direct {
		involvement = "everything"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memberships(room_id,user_id,involvement)
 SELECT ?,id,? FROM users WHERE status='active' AND (? OR id IN (SELECT value FROM json_each(?))) ON CONFLICT(room_id,user_id) DO NOTHING`, id, involvement, change.Type == Open, string(members))
	if err == nil && change.Type == Closed {
		_, err = tx.ExecContext(ctx, `DELETE FROM memberships WHERE room_id=? AND user_id NOT IN (SELECT value FROM json_each(?))`, id, string(members))
	}
	return err
}

type RoomPerson struct {
	ID              int64
	Name            string
	Selected, Fixed bool
}

// RoomPeople lists current members first. Only a new closed room fixes
// the creator's selection. Existing members can remove themselves.
func RoomPeople(ctx context.Context, db *sql.DB, viewer, room int64, kind string) ([]RoomPerson, error) {
	if kind == Open {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.name,
 m.user_id IS NOT NULL OR (?1=0 AND u.id=?2) AS selected
 FROM users u LEFT JOIN memberships m ON m.user_id=u.id AND m.room_id=?1
 WHERE u.status='active' AND (?3 OR (?1=0 AND u.id<>?2) OR (?1<>0 AND m.user_id IS NOT NULL))
 ORDER BY selected DESC,lower(u.name),u.id`, room, viewer, kind == Closed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var people []RoomPerson
	for rows.Next() {
		var p RoomPerson
		if err := rows.Scan(&p.ID, &p.Name, &p.Selected); err != nil {
			return nil, err
		}
		p.Fixed = room == 0 && p.Selected
		people = append(people, p)
	}
	if kind == Direct && room != 0 && len(people) > 1 {
		people = slices.DeleteFunc(people, func(p RoomPerson) bool { return p.ID == viewer })
	}
	return people, rows.Err()
}
