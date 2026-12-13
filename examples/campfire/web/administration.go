package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"grail/examples/campfire/chat"
	"grail/web"
)

func (a *app) roomRoutes(rooms web.Routes) {
	for _, kind := range []string{"open", "closed", "direct"} {
		form := a.authenticated(a.roomForm(kind))
		actions := web.Actions{New: form, Create: form, Edit: form}
		if kind == "direct" {
			actions.Destroy = a.authenticated(a.removeRoom(true))
		} else {
			actions.Show = a.authenticated(a.sharedRoom)
			actions.Update = form
		}
		rooms.Resources(kind+"s", "id", actions)
	}
	rooms.Member("GET", "{id}/{anchor}", a.authenticated(a.atMessage))
}

func (a *app) roomIndex(w http.ResponseWriter, r *http.Request, s chat.Session) {
	room, err := s.User.AccessibleRooms().Last(r.Context(), a.db)
	roomResult(w, r, room.ID, err)
}

func (a *app) sharedRoom(w http.ResponseWriter, r *http.Request, s chat.Session) {
	id, err := web.ID(r)
	if err == nil {
		_, err = s.User.AccessibleRooms().Where(chat.Rooms.ID.Eq(id), chat.Rooms.Kind.In("open", "closed")).First(r.Context(), a.db)
	}
	roomResult(w, r, id, err)
}

func roomResult(w http.ResponseWriter, r *http.Request, id int64, err error) {
	switch {
	case errors.Is(err, chat.ErrForbidden):
		http.Error(w, "Forbidden", 403)
	case errors.Is(err, chat.ErrRoom):
		http.Error(w, err.Error(), 422)
	case errors.Is(err, pgx.ErrNoRows), err == nil && id == 0:
		http.Redirect(w, r, "/", 302)
	case err != nil:
		web.Failure(w, r, err)
	default:
		http.Redirect(w, r, web.Paths("/rooms").Show(id), 302)
	}
}

func (a *app) removeRoom(direct bool) func(http.ResponseWriter, *http.Request, chat.Session) {
	return func(w http.ResponseWriter, r *http.Request, s chat.Session) {
		id, err := web.ID(r)
		if err == nil {
			err = chat.RemoveRoom(r.Context(), a.db, *s.User, id, direct)
		}
		roomResult(w, r, 0, err)
	}
}

func (a *app) roomForm(kind string) func(http.ResponseWriter, *http.Request, chat.Session) {
	return func(w http.ResponseWriter, r *http.Request, s chat.Session) {
		var id int64
		if r.PathValue("id") != "" {
			var err error
			id, err = web.ID(r)
			if err != nil {
				roomResult(w, r, 0, err)
				return
			}
		}
		if r.Method == "GET" || r.Method == "HEAD" {
			p, err := a.editRoom(r, *s.User, id, kind)
			if err != nil {
				roomResult(w, r, 0, err)
				return
			}
			p.render(w, r, "roomForm", 200)
			return
		}
		var ids []int64
		for _, raw := range r.PostForm["user_ids[]"] {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 1 {
				http.Error(w, "Invalid member.", 400)
				return
			}
			ids = append(ids, n)
		}
		var room chat.Room
		var err error
		if kind == "direct" {
			room, err = s.User.Direct(r.Context(), a.db, ids...)
		} else {
			input := chat.SharedRoom{Kind: kind, Name: r.PostForm.Get("room[name]"), Members: ids}
			room, err = input.Save(r.Context(), a.db, *s.User, id)
		}
		roomResult(w, r, room.ID, err)
	}
}

func (a *app) editRoom(r *http.Request, u chat.User, id int64, kind string) (page, error) {
	ctx := r.Context()
	p := page{Room: chat.Room{Kind: kind, Name: "New room"}, Selected: map[int64]bool{u.ID: true}}
	if id == 0 {
		if err := a.authorizeRoomCreate(ctx, u, kind); err != nil {
			return p, err
		}
		return a.loadRoomCandidates(ctx, u, kind, p)
	}
	room, err := u.AccessibleRooms().Where(chat.Rooms.ID.Eq(id)).First(ctx, a.db)
	if err != nil {
		return p, err
	}
	if (kind == "direct") != (room.Kind == "direct") {
		return p, pgx.ErrNoRows
	}
	p.Room = room
	p.Room.Kind = kind
	p.Manage = room.ManagedBy(u)
	if kind != "direct" && !p.Manage {
		return p, chat.ErrForbidden
	}
	if kind == "direct" {
		p.People, err = chat.Rooms.UsersThroughMemberships.For(room).Order(chat.Users.Name.Asc()).All(ctx, a.db)
		return p, err
	}
	if kind == "closed" {
		members, err := chat.Rooms.Memberships.For(room).All(ctx, a.db)
		if err != nil {
			return p, err
		}
		for _, m := range members {
			p.Selected[m.UserID] = true
		}
	}
	return a.loadRoomCandidates(ctx, u, kind, p)
}

func (a *app) authorizeRoomCreate(ctx context.Context, u chat.User, kind string) error {
	if kind == "direct" {
		return nil
	}
	account, err := chat.FindAccount(ctx, a.db, 1)
	if err != nil {
		return err
	}
	if !account.CanCreateRooms(u) {
		return chat.ErrForbidden
	}
	return nil
}

func (a *app) loadRoomCandidates(ctx context.Context, u chat.User, kind string, p page) (page, error) {
	if kind == "open" {
		return p, nil
	}
	users := chat.Users.Where(chat.Users.Status.Eq("active"))
	if kind == "direct" {
		users = users.Where(chat.Users.ID.Eq(u.ID).Not())
	}
	var err error
	p.People, err = users.Order(chat.Users.Name.Lower().Asc()).All(ctx, a.db)
	return p, err
}
