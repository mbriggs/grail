package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/examples/campfire/chat"
	"grail/web"
)

func (a *app) home(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var last int64
	if c, err := r.Cookie(web.HostCookieName(r, "last_room")); err == nil {
		last, _ = strconv.ParseInt(c.Value, 10, 64)
	}
	room, err := s.User.LandingRoom(r.Context(), a.db, last)
	if errors.Is(err, pgx.ErrNoRows) {
		a.showRooms(w, r, s, 0)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	http.Redirect(w, r, web.Paths("/rooms").Show(room.ID), http.StatusFound)
}

func (a *app) atMessage(w http.ResponseWriter, r *http.Request, s chat.Session) {
	raw, ok := strings.CutPrefix(r.PathValue("anchor"), "@")
	id, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || id < 1 {
		http.NotFound(w, r)
		return
	}
	r.SetPathValue("anchor", raw)
	a.room(w, r, s)
}

func (a *app) room(w http.ResponseWriter, r *http.Request, s chat.Session) {
	id, err := web.ID(r)
	if err != nil {
		http.Redirect(w, r, "/", 302)
		return
	}
	a.showRooms(w, r, s, id)
}

func (a *app) showRooms(w http.ResponseWriter, r *http.Request, s chat.Session, id int64) {
	rooms, err := s.User.RoomList(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	account, err := chat.FindAccount(r.Context(), a.db, 1)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p := page{Rooms: rooms, Name: s.User.Name, CanCreate: account.CanCreateRooms(*s.User)}
	if id == 0 {
		p.render(w, r, "room", 200)
		return
	}
	for _, room := range rooms {
		if room.ID == id {
			p.Room = room
			break
		}
	}
	if p.Room.ID == 0 {
		http.Redirect(w, r, "/", 302)
		return
	}
	p.Live = a.cable != nil
	if p.Live && a.streams != nil {
		p.Stream, err = a.streams.Sign(streamName("Room", id, "messages"), time.Time{})
		if err != nil {
			web.Failure(w, r, err)
			return
		}
	}
	p.Viewer = *s.User
	unread, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(s.UserID), chat.Memberships.UnreadAt.IsNotNull()).All(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p.Unread = make(map[int64]bool)
	for _, m := range unread {
		p.Unread[m.RoomID] = true
	}
	if err := p.loadMessages(r, a.db); err != nil {
		web.Failure(w, r, err)
		return
	}
	p.Manage = p.Room.ManagedBy(*s.User)
	cookie(w, r, "last_room", strconv.FormatInt(id, 10), 20*365*24*3600)
	p.render(w, r, "room", 200)
}

func (a *app) avatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	avatar, err := chat.FindAvatar(r.Context(), a.db, s.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Redirect(w, r, "/assets/default-avatar.svg", 302)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(avatar.Data)
}
