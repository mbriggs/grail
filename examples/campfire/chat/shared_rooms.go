package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

const (
	Open   = "Rooms::Open"
	Closed = "Rooms::Closed"
	Direct = "Rooms::Direct"
)

var (
	ErrRoomInput = errors.New("invalid room name or members")
	ErrRoomName  = fmt.Errorf("%w: blank name", ErrRoomInput)
	ErrEmptyRoom = fmt.Errorf("%w: no members", ErrRoomInput)
)

func DirectoryTopic(user int64) string { return fmt.Sprintf("user:%d:rooms", user) }

func directoryRefresh(user int64) cable.Broadcast {
	return cable.Broadcast{Topic: DirectoryTopic(user), Payload: []byte("refresh")}
}

// The room and sidebar omit the viewer. Shared search cards name everyone.
const roomTitle = directNames + " AND other.user_id<>viewer.id" + nameOrder
const searchRoomTitle = directNames + nameOrder

const directNames = `
 CASE WHEN r.type='Rooms::Direct' THEN coalesce(
   (SELECT group_concat(name, CASE WHEN following IS NOT NULL THEN ', ' WHEN pos = 2 THEN ' and ' ELSE ', and ' END)
    FROM (SELECT u.name, row_number() OVER members AS pos, lead(other.user_id) OVER members AS following
          FROM memberships other JOIN users u ON other.user_id=u.id
          WHERE other.room_id=r.id`
const nameOrder = `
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
	AvatarPath      string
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
	title := cases.Title(language.Und)
	labels := make([]string, len(r.Members))
	for i, p := range r.Members {
		words := strings.Fields(p.Name)
		for _, word := range words[:min(3, len(words))] {
			_, size := utf8.DecodeRuneInString(word)
			labels[i] += title.String(word[:size])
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
			} else if p.ID == viewer {
				sidebar.AvatarPath = p.AvatarPath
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

// Keep the viewer's settings portrait separate from suggestions and
// self pings. Fetch all three from the same snapshot.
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
 UNION ALL SELECT NULL,?1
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
	return accessibleRoom(user, id).Where(Rooms.Type.In(Open, Closed)).Take(ctx, db)
}

type RoomChange struct {
	Type, Name     string
	Users          []int64
	archivedDirect bool
}

// A Slack direct conversation is identified by everyone in its history.
// Live selections and imported private channels require active accounts.
func (change RoomChange) memberSource() string {
	if change.Type == Direct && change.archivedDirect {
		return "users"
	}
	return "chat_directory"
}

func (change RoomChange) Save(ctx context.Context, db sqlite.DB, user, id int64) (Room, error) {
	switch {
	case change.Type == Direct && id == 0:
		change.Users = append(slices.Clone(change.Users), user)
		change.Name = "Direct conversation"
	case change.Type != Open && change.Type != Closed:
		return Room{}, ErrRoomInput
	case strings.TrimSpace(change.Name) == "":
		return Room{}, ErrRoomName
	case change.Type == Closed && len(change.Users) == 0:
		return Room{}, ErrEmptyRoom
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (Room, error) {
		if change.Type == Direct {
			existing, err := change.directFor(ctx, tx, user)
			if !errors.Is(err, sql.ErrNoRows) {
				return existing, err
			}
		}
		return change.write(ctx, tx, user, id)
	})
}

// The immediate transaction serializes simultaneous requests for the same set.
func (change RoomChange) directFor(ctx context.Context, db sqlite.DB, user int64) (Room, error) {
	// Retain inactive IDs in the requested size. Dropping them could open
	// a smaller conversation with a different audience.
	id := arel.Raw[*Room, int64]([]string{
		`WITH wanted AS (SELECT DISTINCT value FROM json_each(`, `)),
 eligible AS (SELECT id FROM ` + change.memberSource() + ` WHERE id IN (SELECT value FROM wanted))
 SELECT r.id FROM rooms r JOIN memberships m ON m.room_id=r.id
 WHERE r.type='Rooms::Direct' AND r.id IN (SELECT room_id FROM memberships WHERE user_id=`, `)
 GROUP BY r.id HAVING count(*)=(SELECT count(*) FROM wanted)
 AND count(*) FILTER (WHERE m.user_id IN (SELECT id FROM eligible))=count(*) ORDER BY r.id LIMIT 1`,
	}, sqlite.JSON(change.Users), user)
	return Rooms.Where(Rooms.ID.Expr().EqExpr(id)).Take(ctx, db)
}

func (change RoomChange) write(ctx context.Context, tx *sqlite.Tx, user, id int64) (Room, error) {
	var room Room
	var previous RoomSettings
	var err error
	if id == 0 {
		if change.Type != Direct {
			if err := accounts.CheckRoomCreation(ctx, tx, user); err != nil {
				return Room{}, err
			}
		}
		room, err = Rooms.Create(ctx, tx, Rooms.Type.Set(change.Type), Rooms.Name.Set(change.Name), Rooms.CreatorID.Set(user), Rooms.UpdatedAt.Set(time.Now().UnixMicro()))
	} else {
		previous, err = editAccess(ctx, tx, user, id, change.Type)
		if err != nil {
			return Room{}, err
		}
		if !previous.CanAdminister {
			return Room{}, accounts.ErrForbidden
		}
		room, err = Rooms.Update(ctx, tx, id, Rooms.Type.Set(change.Type), Rooms.Name.Set(change.Name))
	}
	if err != nil {
		return Room{}, err
	}
	return room, change.revise(ctx, tx, room.ID, previous.Type)
}

func (change RoomChange) revise(ctx context.Context, tx *sqlite.Tx, id int64, previous string) error {
	// Grant everyone access when the room becomes open, never on a rename.
	if previous != Open || change.Type != Open {
		if err := change.grantMembers(ctx, tx, id); err != nil {
			return err
		}
	}
	var revoked []int64
	if previous != "" && change.Type == Closed {
		var err error
		revoked, err = revokeMembers(ctx, tx, id, change.Users)
		if err != nil {
			return err
		}
	}
	members := Memberships.Where(Memberships.RoomID.Eq(id))
	// A ban retains memberships. Count only active grantees so a stale
	// selection fails even when the banned user was already a member.
	if change.Type != Open {
		members = members.Join(activeUser())
	}
	after, err := sqlite.Pluck(ctx, tx, Memberships.UserID.SelectFrom(members))
	if err != nil {
		return err
	}
	if change.Type != Open {
		wanted := slices.Clone(change.Users)
		slices.Sort(wanted)
		if len(after) != len(slices.Compact(wanted)) {
			return ErrRoomInput
		}
	}
	return refreshDirectories(ctx, tx, revoked, after)
}

// Use the deleted rows as the disconnect list, including users whose
// accounts are no longer active. A room deletion keeps nobody.
func revokeMembers(ctx context.Context, tx *sqlite.Tx, id int64, keep []int64) ([]int64, error) {
	query := "DELETE FROM memberships WHERE room_id=?"
	args := []any{id}
	if len(keep) != 0 {
		query += " AND user_id NOT IN (SELECT value FROM json_each(?))"
		args = append(args, sqlite.JSON(keep))
	}
	return sqlite.Collect(ctx, tx, query+" RETURNING user_id", args, scanID)
}

func scanID(row sqlite.Row) (int64, error) {
	var id int64
	err := row.Scan(&id)
	return id, err
}

func refreshDirectories(ctx context.Context, tx *sqlite.Tx, revoked, current []int64) error {
	batch := make([]cable.Broadcast, 0, len(current)+2*len(revoked))
	for _, user := range current {
		batch = append(batch, directoryRefresh(user))
	}
	for _, user := range revoked {
		command, err := accounts.RemoteUser(user).DisconnectCommand(true)
		if err != nil {
			return err
		}
		batch = append(batch, directoryRefresh(user), command)
	}
	return (cable.SQLite{DB: tx}).BroadcastBatch(ctx, batch)
}

func (r Room) Shared() bool { return r.Type == Open || r.Type == Closed }

func (change RoomChange) grantMembers(ctx context.Context, tx *sqlite.Tx, id int64) error {
	grant := `INSERT INTO memberships(room_id,user_id,involvement)
 SELECT ?,id,? FROM ` + change.memberSource() + ` WHERE `
	const keep = " ON CONFLICT(room_id,user_id) DO NOTHING"
	if change.Type == Open {
		_, err := tx.ExecContext(ctx, grant+"true"+keep, id, "mentions")
		return err
	}
	members := sqlite.JSON(change.Users)
	involvement := "mentions"
	if change.Type == Direct {
		involvement = "everything"
	}
	_, err := tx.ExecContext(ctx, grant+"id IN (SELECT value FROM json_each(?))"+keep, id, involvement, members)
	return err
}
