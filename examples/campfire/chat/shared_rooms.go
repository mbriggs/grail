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

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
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

type DirectoryEntry struct {
	Mode string
	Room
	Unread bool
}

func (r DirectoryEntry) Hidden() bool { return r.Mode == "invisible" }

func (r DirectoryEntry) Involvement() Involvement {
	return Involvement{RoomID: r.ID, Mode: r.Mode, Direct: r.Type == Direct}
}

type Sidebar struct {
	AvatarPath      string
	Directs, Shared []SidebarRoom
	Pings           []Ping
}

type SidebarRoom struct {
	Members []Ping
	DirectoryEntry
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
	Name, AvatarPath string
	ID               int64
}

func (p Ping) FirstName() string { return accounts.FirstName(p.Name) }

// SidebarFor reads one snapshot so a new direct room cannot appear alongside
// a suggestion for the same person.
func SidebarFor(ctx context.Context, db record.DB, viewer int64) (Sidebar, error) {
	return sqlite.Snapshot(ctx, db, func(snapshot record.DB) (Sidebar, error) {
		rooms, err := Directory(ctx, snapshot, viewer)
		if err != nil {
			return Sidebar{}, err
		}
		people, err := sidebarPeople(ctx, snapshot, viewer)
		if err != nil {
			return Sidebar{}, err
		}
		members := make(map[int64][]Ping)
		var sidebar Sidebar
		for _, p := range people {
			if p.room != nil {
				id := *p.room
				members[id] = append(members[id], p.Ping)
			} else if p.ID == viewer {
				sidebar.AvatarPath = p.AvatarPath
			} else {
				sidebar.Pings = append(sidebar.Pings, p.Ping)
			}
		}
		for _, room := range rooms {
			entry := SidebarRoom{DirectoryEntry: room, Members: members[room.ID]}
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
	room *int64
	Ping
}

// Keep the viewer's settings portrait separate from suggestions and
// self pings. Fetch all three from the same snapshot.
func sidebarPeople(ctx context.Context, db record.DB, viewer int64) ([]sidebarPerson, error) {
	var people []sidebarPerson
	err := sidebarParticipants(ctx, db, viewer, func(row sidebarParticipantsRow) error {
		path, err := accounts.NewAvatarLink(row.Secret, row.Version).Path(row.ID, row.Name)
		if err != nil {
			return err
		}
		people = append(people, sidebarPerson{Ping: Ping{ID: row.ID, Name: row.Name, AvatarPath: path}, room: row.RoomID})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return people, nil
}

func Directory(ctx context.Context, db record.DB, user int64) ([]DirectoryEntry, error) {
	return directory(ctx, db, user, true)
}

type ProfileRooms struct {
	Shared, Directs []DirectoryEntry
}

func RoomsForProfile(ctx context.Context, db record.DB, user int64) (ProfileRooms, error) {
	var p ProfileRooms
	rooms, err := directory(ctx, db, user, false)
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

func directory(ctx context.Context, db record.DB, user int64, recent bool) ([]DirectoryEntry, error) {
	rooms := []DirectoryEntry{}
	err := roomDirectory(ctx, db, user, recent, func(row roomDirectoryRow) error {
		rooms = append(rooms, DirectoryEntry{Room: Room{ID: row.ID, Name: row.Name, Type: row.Kind}, Mode: row.Mode, Unread: row.Unread})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rooms, nil
}

func SharedRoom(ctx context.Context, db record.DB, user, id int64) (Room, error) {
	return loadRoom(ctx, db, accessibleRoom(user, id).Where(Rooms.Type.In(Open, Closed)))
}

type RoomChange struct {
	Type, Name     string
	Users          []int64
	archivedDirect bool
}

// A Slack direct conversation is identified by everyone in its history.
// Live selections and imported private channels require active accounts.
func (change RoomChange) includeInactive() bool {
	return change.Type == Direct && change.archivedDirect
}

func (change RoomChange) Save(ctx context.Context, store events.Store, user, id int64) (Room, error) {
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
	return record.Transaction(ctx, store.DB, func(tx record.Tx) (Room, error) {
		if change.Type == Direct {
			existing, err := change.directFor(ctx, tx, user)
			if !errors.Is(err, sql.ErrNoRows) {
				return existing, err
			}
		}
		return change.write(ctx, store.In(tx), user, id)
	})
}

// The immediate transaction serializes simultaneous requests for the same set.
func (change RoomChange) directFor(ctx context.Context, db record.DB, user int64) (Room, error) {
	// Retain inactive IDs in the requested size. Dropping them could open
	// a smaller conversation with a different audience.
	return existingDirect(ctx, db, change.Users, user, change.includeInactive())
}

func (change RoomChange) write(ctx context.Context, w events.Write, user, id int64) (Room, error) {
	tx := w.Tx
	var room Room
	var previous RoomSettings
	var err error
	if id == 0 {
		if change.Type != Direct {
			if checkRoomCreationErr := accounts.CheckRoomCreation(ctx, tx, user); checkRoomCreationErr != nil {
				return Room{}, checkRoomCreationErr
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
	return room, change.revise(ctx, w, room.ID, previous.Type)
}

func (change RoomChange) revise(ctx context.Context, w events.Write, id int64, previous string) error {
	tx := w.Tx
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
	after, err := record.Pluck(ctx, tx, Memberships.UserID.SelectFrom(members))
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
	return refreshDirectories(ctx, w.Log(), revoked, after)
}

func refreshDirectories(ctx context.Context, log cable.Log, revoked, current []int64) error {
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
	return log.BroadcastBatch(ctx, batch)
}

func (r Room) Shared() bool { return r.Type == Open || r.Type == Closed }

func (change RoomChange) grantMembers(ctx context.Context, tx record.Tx, id int64) error {
	if change.Type == Open {
		return grantOpen(ctx, tx, id)
	}
	involvement := "mentions"
	if change.Type == Direct {
		involvement = "everything"
	}
	return grantSelected(ctx, tx, id, involvement, change.Users, change.includeInactive())
}
