package chat

import (
	"context"
	"database/sql"
	"slices"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type RoomSettings struct {
	Name, Type    string
	People        []RoomPerson
	CanAdminister bool
}

func RoomForEdit(ctx context.Context, db *sql.DB, user, id int64, kind string) (RoomSettings, error) {
	if id == 0 {
		people, err := roomPeople(ctx, sqlite.Wrap(db), user, id, kind)
		return RoomSettings{People: people}, err
	}
	return sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (RoomSettings, error) {
		return roomSettings(ctx, sqlite.Wrap(reader), user, id, kind)
	})
}

// Read the participant list in the same snapshot as the viewer's membership.
func roomSettings(ctx context.Context, db record.DB, user, id int64, kind string) (RoomSettings, error) {
	room, err := editAccess(ctx, db, user, id, kind)
	if err != nil {
		return RoomSettings{}, err
	}
	room.People, err = roomPeople(ctx, db, user, id, kind)
	return room, err
}

// Writes repeat this check under the writer lock. Only the directs
// controller lets every participant administer the conversation.
func editAccess(ctx context.Context, db record.DB, user, id int64, namespace string) (RoomSettings, error) {
	row, err := roomHeader(ctx, db, user, id)
	if err != nil {
		return RoomSettings{}, err
	}
	if row.Bot {
		return RoomSettings{}, sql.ErrNoRows
	}
	room := RoomSettings{Name: row.Name, Type: row.Kind, CanAdminister: row.CanAdminister}
	switch namespace {
	case Direct:
		if room.Type != Direct {
			return RoomSettings{}, sql.ErrNoRows
		}
		room.CanAdminister = true
	case Open, Closed:
		if room.Type != Open && room.Type != Closed {
			return RoomSettings{}, sql.ErrNoRows
		}
	case "":
		// The base route uses the ordinary creator/admin rule.
	default:
		return RoomSettings{}, sql.ErrNoRows
	}
	return room, nil
}

type RoomPerson struct {
	AvatarPath, Title string
	Name              string
	ID                int64
	Selected, Fixed   bool
}

type participant struct {
	Version  *int64
	Bio      *string
	Name     string
	ID       int64
	Selected bool
}

// roomPeople lists current members first. Only a new closed room fixes
// the creator's selection. Existing members can remove themselves.
func roomPeople(ctx context.Context, db record.DB, viewer, room int64, kind string) ([]RoomPerson, error) {
	key, err := accounts.SigningSecret(ctx, db)
	if err != nil {
		return nil, err
	}
	avatars, err := accounts.NewAvatarPaths(key)
	if err != nil {
		return nil, err
	}
	people := []RoomPerson{}
	add := func(row participant) error {
		p := RoomPerson{ID: row.ID, Name: row.Name, Selected: row.Selected, Fixed: room == 0 && kind == Closed && row.ID == viewer}
		if row.Bio != nil {
			p.Title = accounts.UserTitle(row.Name, *row.Bio)
		}
		path, pathErr := avatars.Path(p.ID, p.Name, row.Version)
		if pathErr != nil {
			return pathErr
		}
		p.AvatarPath = path
		people = append(people, p)
		return nil
	}
	switch {
	case kind == Direct && room != 0:
		// Preserve the participants of an existing direct, including deactivated accounts.
		err = directParticipants(ctx, db, room, add)
	case kind == Closed:
		err = closedRoomPeople(ctx, db, room, add)
	default:
		err = selectablePeople(ctx, db, viewer, kind == Direct, add)
	}
	if err != nil {
		return nil, err
	}
	if kind == Direct && room != 0 && len(people) > 1 {
		people = slices.DeleteFunc(people, func(p RoomPerson) bool { return p.ID == viewer })
	}
	return people, err
}
