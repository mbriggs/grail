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
	"unicode"
	"unicode/utf8"

	"github.com/mbriggs/grail/arel"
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

func directoryRefresh(user int64) cable.Broadcast {
	return cable.Broadcast{Topic: DirectoryTopic(user), Payload: []byte("refresh")}
}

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

type Sidebar struct {
	Directs, Shared []SidebarRoom
	Pings           []Ping
}

type SidebarRoom struct {
	DirectoryEntry
	Members []Ping
}

func (r SidebarRoom) Portraits() []Ping {
	return r.Members[:min(4, len(r.Members))]
}

func (r SidebarRoom) Label() string {
	switch len(r.Members) {
	case 0:
		return r.Name
	case 1:
		return r.Members[0].FirstName()
	}
	labels := make([]string, len(r.Members))
	for i, p := range r.Members {
		words := strings.Fields(p.Name)
		for _, word := range words[:min(3, len(words))] {
			first, _ := utf8.DecodeRuneInString(word)
			labels[i] += string(unicode.ToUpper(first))
		}
	}
	if len(labels) == 2 {
		return strings.Join(labels, "+")
	}
	last := len(labels) - 1
	return strings.Join(labels[:last], ", ") + ", and " + labels[last]
}

type Ping struct {
	ID               int64
	Name, AvatarPath string
}

func (p Ping) FirstName() string { return firstName(p.Name) }

func firstName(name string) string {
	if words := strings.Fields(name); len(words) > 0 {
		return words[0]
	}
	return ""
}

// A new direct must not appear alongside a suggestion for the same person.
func SidebarFor(ctx context.Context, db *sql.DB, viewer int64) (Sidebar, error) {
	return sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (Sidebar, error) {
		rooms, err := Directory(ctx, reader, viewer)
		if err != nil {
			return Sidebar{}, err
		}
		people, err := sidebarPeople(ctx, reader, viewer)
		if err != nil {
			return Sidebar{}, err
		}
		members := make(map[int64][]Ping)
		var sidebar Sidebar
		for _, p := range people {
			if p.room.Valid {
				id := p.room.Int64
				members[id] = append(members[id], p.Ping)
			} else {
				sidebar.Pings = append(sidebar.Pings, p.Ping)
			}
		}
		for _, room := range rooms {
			entry := SidebarRoom{room, members[room.ID]}
			if room.Shared() {
				sidebar.Shared = append(sidebar.Shared, entry)
			} else {
				sidebar.Directs = append(sidebar.Directs, entry)
			}
		}
		return sidebar, nil
	})
}

type sidebarPerson struct {
	Ping
	room sql.NullInt64
}

// Count the viewer towards Once's suggestion limit, but show their
// portrait only in a self ping. NULL room IDs mark suggestions.
func sidebarPeople(ctx context.Context, db sqlite.DB, viewer int64) ([]sidebarPerson, error) {
	return sqlite.Collect(ctx, db, `WITH participants AS (
 SELECT mine.room_id,other.user_id FROM memberships mine
 JOIN rooms r ON r.id=mine.room_id AND r.type='Rooms::Direct'
 JOIN memberships other ON other.room_id=mine.room_id
 WHERE mine.user_id=?1
), suggestions AS (
 SELECT id FROM users WHERE status='active' AND id<>?1 AND id NOT IN (SELECT user_id FROM participants)
 ORDER BY id LIMIT max(0,19-(SELECT count(DISTINCT user_id) FROM participants))
), people AS (
 SELECT room_id,user_id FROM participants WHERE user_id<>?1 OR room_id NOT IN
   (SELECT room_id FROM participants WHERE user_id<>?1)
 UNION ALL SELECT NULL,id FROM suggestions
)
SELECT p.room_id,u.id,u.name,`+avatarFields+`
 FROM users u JOIN users viewer ON viewer.id=?1 AND viewer.status='active'`+avatarJoins+`
 JOIN people p ON p.user_id=u.id ORDER BY p.room_id,u.id`, []any{viewer}, func(row sqlite.Row) (sidebarPerson, error) {
		var p sidebarPerson
		var photo avatarLink
		if err := row.Scan(&p.room, &p.ID, &p.Name, &photo.secret, &photo.version); err != nil {
			return sidebarPerson{}, err
		}
		path, err := photo.path(p.ID, p.Name)
		p.AvatarPath = path
		return p, err
	})
}

func Directory(ctx context.Context, db sqlite.DB, user int64) ([]DirectoryEntry, error) {
	return directory(ctx, db, user, ` ORDER BY
 r.type='Rooms::Direct' DESC,
 CASE WHEN r.type='Rooms::Direct' THEN r.updated_at END DESC,
 lower(r.name),r.id`)
}

func directory(ctx context.Context, db sqlite.DB, user int64, order string) ([]DirectoryEntry, error) {
	return sqlite.Collect(ctx, db, directorySQL+order, []any{user}, func(row sqlite.Row) (DirectoryEntry, error) {
		var r DirectoryEntry
		err := row.Scan(&r.ID, &r.Name, &r.Type, &r.Mode, &r.Unread)
		return r, err
	})
}

// Read with the session for navigation and again inside the creation transaction.
const canCreateRooms = "(role='administrator' OR EXISTS (SELECT 1 FROM accounts WHERE id=1 AND NOT restrict_room_creation))"

func SharedRoom(ctx context.Context, db sqlite.DB, user, id int64) (Room, error) {
	access := activeMemberships(user).Where(Memberships.RoomID.Eq(id))
	return Rooms.Where(Rooms.Type.In(Open, Closed), Rooms.ID.InQuery(Memberships.RoomID.SelectFrom(access.Query()))).First(ctx, db)
}

type RoomChange struct {
	Type, Name string
	Users      []int64
}

func (change RoomChange) Save(ctx context.Context, db sqlite.DB, user, id int64) (Room, error) {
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
func directFor(ctx context.Context, db sqlite.DB, user int64, ids []int64) (Room, error) {
	members, err := json.Marshal(ids)
	if err != nil {
		return Room{}, err
	}
	id := arel.Raw[*Room, int64]([]string{
		`WITH wanted AS (SELECT DISTINCT value FROM json_each(`, `))
 SELECT r.id FROM rooms r JOIN memberships m ON m.room_id=r.id
 WHERE r.type='Rooms::Direct' AND r.id IN (SELECT room_id FROM memberships WHERE user_id=`, `)
 GROUP BY r.id HAVING count(*)=(SELECT count(*) FROM wanted)
 AND count(*) FILTER (WHERE m.user_id IN (SELECT value FROM wanted))=count(*) ORDER BY r.id LIMIT 1`,
	}, string(members), user)
	return Rooms.Where(Rooms.ID.Expr().EqExpr(id)).Take(ctx, db)
}

func (change RoomChange) write(ctx context.Context, tx *sqlite.Tx, user, id int64) (Room, error) {
	if id == 0 {
		if change.Type != Direct {
			var ok bool
			err := sqlite.ScanRow(ctx, tx, "SELECT "+canCreateRooms+" FROM users WHERE id=? AND status='active' AND role<>'bot'", []any{user}, &ok)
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
	members := Memberships.Where(Memberships.RoomID.Eq(id))
	before, err := sqlite.Pluck(ctx, tx, Memberships.UserID.SelectFrom(members.Query()))
	if err != nil {
		return err
	}
	if err := change.applyMembers(ctx, tx, id); err != nil {
		return err
	}
	// A ban retains memberships. Count only active grantees so a stale
	// selection fails even when the banned user was already a member.
	if change.Type != Open {
		members = members.Join(Memberships.User.Where(Users.Status.Eq("active")).Join("grantee"))
	}
	after, err := sqlite.Pluck(ctx, tx, Memberships.UserID.SelectFrom(members.Query()))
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

func refreshDirectories(ctx context.Context, tx *sqlite.Tx, before, after []int64) error {
	// Only notify former and current members. The payload carries no room data.
	users := map[int64]bool{}
	for _, user := range before {
		users[user] = false
	}
	for _, user := range after {
		users[user] = true
	}
	batch := make([]cable.Broadcast, 0, len(users))
	for user, retained := range users {
		batch = append(batch, directoryRefresh(user))
		if !retained {
			command, err := RemoteUser(user).DisconnectCommand(true)
			if err != nil {
				return err
			}
			batch = append(batch, command)
		}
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
		return sqlite.Collect(ctx, db, "SELECT id,name FROM users WHERE status='active' ORDER BY lower(name),id", nil, func(row sqlite.Row) (RoomPerson, error) {
			var p RoomPerson
			err := row.Scan(&p.ID, &p.Name)
			return p, err
		})
	}
	people, err := sqlite.Collect(ctx, db, `SELECT u.id,u.name,
 m.user_id IS NOT NULL OR (?1=0 AND u.id=?2) AS selected
 FROM users u LEFT JOIN memberships m ON m.user_id=u.id AND m.room_id=?1
 WHERE u.status='active' AND (?3 OR (?1=0 AND u.id<>?2) OR (?1<>0 AND m.user_id IS NOT NULL))
 ORDER BY selected DESC,lower(u.name),u.id`, []any{room, viewer, kind == Closed}, func(row sqlite.Row) (RoomPerson, error) {
		var p RoomPerson
		err := row.Scan(&p.ID, &p.Name, &p.Selected)
		p.Fixed = room == 0 && p.Selected
		return p, err
	})
	if kind == Direct && room != 0 && len(people) > 1 {
		people = slices.DeleteFunc(people, func(p RoomPerson) bool { return p.ID == viewer })
	}
	return people, err
}
