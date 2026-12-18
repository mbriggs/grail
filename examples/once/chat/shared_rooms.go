package chat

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
	"github.com/mbriggs/grail/examples/once/accounts"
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

func (p Ping) FirstName() string { return accounts.FirstName(p.Name) }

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
SELECT p.room_id,u.id,u.name,`+accounts.AvatarFields+`
 FROM users u JOIN users viewer ON viewer.id=?1 AND viewer.status='active'`+accounts.AvatarJoins+`
 JOIN people p ON p.user_id=u.id ORDER BY p.room_id,u.id`, []any{viewer}, func(row sqlite.Row) (sidebarPerson, error) {
		var p sidebarPerson
		var photo accounts.AvatarLink
		if err := row.Scan(&p.room, &p.ID, &p.Name, &photo.Secret, &photo.Version); err != nil {
			return sidebarPerson{}, err
		}
		path, err := photo.Path(p.ID, p.Name)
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

type ProfileRooms struct {
	Shared, Directs []DirectoryEntry
}

func RoomsForProfile(ctx context.Context, db sqlite.DB, user int64) (ProfileRooms, error) {
	var p ProfileRooms
	rooms, err := directory(ctx, db, user, " ORDER BY lower(r.name),r.id")
	if err != nil {
		return ProfileRooms{}, err
	}
	for _, room := range rooms {
		if room.Shared() {
			p.Shared = append(p.Shared, room)
		} else {
			p.Directs = append(p.Directs, room)
		}
	}
	return p, nil
}

func directory(ctx context.Context, db sqlite.DB, user int64, order string) ([]DirectoryEntry, error) {
	return sqlite.Collect(ctx, db, directorySQL+order, []any{user}, func(row sqlite.Row) (DirectoryEntry, error) {
		var r DirectoryEntry
		err := row.Scan(&r.ID, &r.Name, &r.Type, &r.Mode, &r.Unread)
		return r, err
	})
}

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
	// Retain inactive IDs in the requested size. Dropping them could open
	// a smaller conversation with a different audience.
	id := arel.Raw[*Room, int64]([]string{
		`WITH wanted AS (SELECT DISTINCT value FROM json_each(`, `)),
 active AS (SELECT id FROM chat_directory WHERE id IN (SELECT value FROM wanted))
 SELECT r.id FROM rooms r JOIN memberships m ON m.room_id=r.id
 WHERE r.type='Rooms::Direct' AND r.id IN (SELECT room_id FROM memberships WHERE user_id=`, `)
 GROUP BY r.id HAVING count(*)=(SELECT count(*) FROM wanted)
 AND count(*) FILTER (WHERE m.user_id IN (SELECT id FROM active))=count(*) ORDER BY r.id LIMIT 1`,
	}, string(members), user)
	return Rooms.Where(Rooms.ID.Expr().EqExpr(id)).Take(ctx, db)
}

func (change RoomChange) write(ctx context.Context, tx *sqlite.Tx, user, id int64) (Room, error) {
	if id == 0 {
		if change.Type != Direct {
			if err := accounts.CheckRoomCreation(ctx, tx, user); err != nil {
				return Room{}, err
			}
		}
		return Rooms.Create(ctx, tx, Rooms.Type.Set(change.Type), Rooms.Name.Set(change.Name), Rooms.CreatorID.Set(user), Rooms.UpdatedAt.Set(time.Now().UnixMicro()))
	}
	room, allowed, err := RoomForEdit(ctx, tx, user, id, change.Type)
	if err != nil {
		return Room{}, err
	}
	if !allowed {
		return Room{}, accounts.ErrForbidden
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
		members = members.Join(activeUser())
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
			command, err := accounts.RemoteUser(user).DisconnectCommand(true)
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
	const grant = `INSERT INTO memberships(room_id,user_id,involvement)
 SELECT ?,id,? FROM chat_directory WHERE `
	const keep = " ON CONFLICT(room_id,user_id) DO NOTHING"
	if change.Type == Open {
		_, err := tx.ExecContext(ctx, grant+"true"+keep, id, "mentions")
		return err
	}
	members, err := json.Marshal(change.Users)
	if err != nil {
		return err
	}
	involvement := "mentions"
	if change.Type == Direct {
		involvement = "everything"
	}
	_, err = tx.ExecContext(ctx, grant+"id IN (SELECT value FROM json_each(?))"+keep, id, involvement, string(members))
	if err == nil && change.Type == Closed {
		_, err = tx.ExecContext(ctx, `DELETE FROM memberships WHERE room_id=? AND user_id NOT IN (SELECT value FROM json_each(?))`, id, string(members))
	}
	return err
}

type RoomPerson struct {
	AvatarPath      string
	ID              int64
	Name            string
	Selected, Fixed bool
}

// RoomPeople lists current members first. Only a new closed room fixes
// the creator's selection. Existing members can remove themselves.
func RoomPeople(ctx context.Context, db *sql.DB, viewer, room int64, kind string) ([]RoomPerson, error) {
	key, err := accounts.SigningSecret(ctx, db)
	if err != nil {
		return nil, err
	}
	avatars, err := accounts.NewAvatarPaths(key)
	if err != nil {
		return nil, err
	}
	query := "SELECT id,name,avatar_version,false FROM chat_directory ORDER BY lower(name),id"
	var args []any
	if kind != Open {
		query = `SELECT u.id,u.name,u.avatar_version,
 m.user_id IS NOT NULL AS selected
 FROM chat_directory u LEFT JOIN memberships m ON m.user_id=u.id AND m.room_id=?1
 WHERE ?3 OR (?1=0 AND u.id<>?2) OR (?1<>0 AND m.user_id IS NOT NULL)
 ORDER BY selected DESC,lower(u.name),u.id`
		args = []any{room, viewer, kind == Closed}
	}
	people, err := sqlite.Collect(ctx, db, query, args, func(row sqlite.Row) (RoomPerson, error) {
		var p RoomPerson
		var version sql.NullInt64
		if err := row.Scan(&p.ID, &p.Name, &version, &p.Selected); err != nil {
			return p, err
		}
		p.Fixed = room == 0 && kind == Closed && p.ID == viewer
		path, err := avatars.Path(p.ID, p.Name, version)
		p.AvatarPath = path
		return p, err
	})
	if kind == Direct && room != 0 && len(people) > 1 {
		people = slices.DeleteFunc(people, func(p RoomPerson) bool { return p.ID == viewer })
	}
	return people, err
}
