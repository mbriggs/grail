package chat

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/record/sqlite"
)

func (h history) run(ctx context.Context) error {
	photos := make(importPhotos)
	for index, source := range h.plan.Rooms {
		var id int64
		err := h.change(ctx, func(tx *sqlite.Tx) error {
			var err error
			id, err = h.room(ctx, tx, source)
			return err
		})
		if err != nil {
			return err
		}
		if err := h.plan.Messages(source, func(m imports.Message) error {
			photos.collect(m)
			return h.write(ctx, id, m)
		}); err != nil {
			return err
		}
		if err := sqlite.TransactionFunc(ctx, h.db, func(tx *sqlite.Tx) error {
			if h.claim != nil {
				if err := h.claim.publish(ctx, tx, ImportRuns.RoomsImported.Set(int64(index+1))); err != nil {
					return err
				}
			}
			_, err := Rooms.Update(ctx, tx, id, Rooms.UpdatedAt.Set(time.Now().UnixMicro()))
			return err
		}); err != nil {
			return err
		}
	}
	return h.avatars(ctx, photos)
}

func (h history) room(ctx context.Context, tx *sqlite.Tx, source imports.Room) (int64, error) {
	key := h.plan.Source + "/room/" + source.ID
	origin, err := ImportOrigins.Find(ctx, tx, key)
	if err == nil {
		return *origin.RoomID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	id, err := h.destination(ctx, tx, source)
	if err != nil {
		return 0, err
	}
	_, err = ImportOrigins.Create(ctx, tx, ImportOrigins.KeyColumn.Set(key), ImportOrigins.RoomID.Set(id))
	return id, err
}

func (h history) destination(ctx context.Context, tx *sqlite.Tx, r imports.Room) (int64, error) {
	if r.Parent != "" {
		parent, err := ImportOrigins.Find(ctx, tx, "discord/room/"+r.Parent)
		if err == nil {
			return *parent.RoomID, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	change := RoomChange{Name: r.Name, Type: Closed}
	creator := h.creator
	if h.plan.Source == "slack" {
		if p, ok := h.plan.Members[r.Creator]; ok {
			id, err := h.person(ctx, tx, p)
			if err != nil {
				return 0, err
			}
			creator = id
		}
		if err := h.slackRoom(ctx, tx, r, &change); err != nil {
			return 0, err
		}
	} else {
		change.Users = []int64{creator}
	}
	return change.importRoom(ctx, tx, creator, r.General)
}
func (change RoomChange) importRoom(ctx context.Context, tx *sqlite.Tx, creator int64, general bool) (int64, error) {
	if change.Type == Open && general {
		original, err := Rooms.First(ctx, tx)
		if err != nil {
			return 0, err
		}
		if original.Type == Open && original.MessagesCount == 0 {
			return original.ID, nil
		}
	}
	if change.Type == Direct {
		existing, err := change.directFor(ctx, tx, change.Users[0])
		if !errors.Is(err, sql.ErrNoRows) {
			return existing.ID, err
		}
	}
	room, err := Rooms.Create(ctx, tx, Rooms.Type.Set(change.Type), Rooms.Name.Set(change.Name), Rooms.CreatorID.Set(creator))
	if err != nil {
		return 0, err
	}
	return room.ID, change.grantMembers(ctx, tx, room.ID)
}

func (h history) slackRoom(ctx context.Context, tx *sqlite.Tx, r imports.Room, change *RoomChange) error {
	switch r.Kind {
	case "channels":
		change.Type = Open
	case "dms", "mpims":
		if len(r.Members) == 0 {
			return imports.ErrUnreadable
		}
		change.Type, change.Name = Direct, "Direct conversation"
		change.archivedDirect = true
	}
	for _, key := range r.Members {
		p, ok := h.plan.Members[key]
		if !ok {
			p = imports.Person{ID: key, Name: "Slack member " + key, Deactivated: true}
		}
		id, err := h.person(ctx, tx, p)
		if err != nil {
			return err
		}
		change.Users = append(change.Users, id)
	}
	return nil
}
