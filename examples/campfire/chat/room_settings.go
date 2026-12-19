package chat

import (
	"context"
	"database/sql"
	"slices"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

type RoomSettings struct {
	Name, Type    string
	CanAdminister bool
	People        []RoomPerson
}

func RoomForEdit(ctx context.Context, db *sql.DB, user, id int64, kind string) (RoomSettings, error) {
	if id == 0 {
		people, err := roomPeople(ctx, db, user, id, kind)
		return RoomSettings{People: people}, err
	}
	return sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (RoomSettings, error) {
		return roomSettings(ctx, reader, user, id, kind)
	})
}

// Read the participant list in the same snapshot as the viewer's membership.
func roomSettings(ctx context.Context, db sqlite.DB, user, id int64, kind string) (RoomSettings, error) {
	room, err := editAccess(ctx, db, user, id, kind)
	if err != nil {
		return RoomSettings{}, err
	}
	room.People, err = roomPeople(ctx, db, user, id, kind)
	return room, err
}

// Writes repeat this check under the writer lock. Only the directs
// controller lets every participant administer the conversation.
func editAccess(ctx context.Context, db sqlite.DB, user, id int64, namespace string) (RoomSettings, error) {
	const query = `SELECT ` + roomTitle + `,r.type,viewer.role='administrator' OR r.creator_id=viewer.id` + roomAccess + ` AND r.id=? AND viewer.role<>'bot'`
	var room RoomSettings
	if err := sqlite.ScanRow(ctx, db, query, []any{user, id}, &room.Name, &room.Type, &room.CanAdminister); err != nil {
		return RoomSettings{}, err
	}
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
	ID                int64
	Name              string
	Selected, Fixed   bool
}

// roomPeople lists current members first. Only a new closed room fixes
// the creator's selection. Existing members can remove themselves.
func roomPeople(ctx context.Context, db sqlite.DB, viewer, room int64, kind string) ([]RoomPerson, error) {
	key, err := accounts.SigningSecret(ctx, db)
	if err != nil {
		return nil, err
	}
	avatars, err := accounts.NewAvatarPaths(key)
	if err != nil {
		return nil, err
	}
	query := "SELECT id,name,avatar_version,bio,false FROM chat_directory ORDER BY lower(name),id"
	var args []any
	switch {
	case kind == Direct && room != 0:
		// A ban or deactivation removes someone from the picker, but
		// their existing pings still belong to the same participants.
		query = `SELECT u.id,u.name,a.version,CASE WHEN u.status='active' THEN u.bio END,true
 FROM memberships m JOIN users u ON u.id=m.user_id
 LEFT JOIN avatars a ON a.user_id=u.id
 WHERE m.room_id=? ORDER BY u.id`
		args = []any{room}
	case kind == Direct:
		query = "SELECT id,name,avatar_version,bio,false FROM chat_directory WHERE id<>? ORDER BY lower(name),id"
		args = []any{viewer}
	case kind == Closed:
		query = `SELECT u.id,u.name,u.avatar_version,u.bio,m.user_id IS NOT NULL AS selected
 FROM chat_directory u LEFT JOIN memberships m ON m.user_id=u.id AND m.room_id=?
 ORDER BY selected DESC,lower(u.name),u.id`
		args = []any{room}
	}
	people, err := sqlite.Collect(ctx, db, query, args, func(row sqlite.Row) (RoomPerson, error) {
		var p RoomPerson
		var version sql.NullInt64
		var bio sql.NullString
		if err := row.Scan(&p.ID, &p.Name, &version, &bio, &p.Selected); err != nil {
			return p, err
		}
		if bio.Valid {
			p.Title = accounts.UserTitle(p.Name, bio.String)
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
