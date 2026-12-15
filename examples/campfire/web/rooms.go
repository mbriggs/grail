package web

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type roomRequest struct {
	views  *web.ViewSnapshot
	user   *chat.User
	roomID int64
}

func (a *app) inRoom(next func(http.ResponseWriter, *http.Request, roomRequest) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Pin before authentication so a reload during session lookup only
		// affects the next request. Downloads still write directly to w.
		views := messageViews.Snapshot()
		s, ok := a.authenticate(w, r)
		if !ok {
			return
		}
		id, err := web.ID(r)
		if err == nil {
			err = next(w, r, roomRequest{views, s.User, id})
		}
		if err != nil {
			roomActionFailure(w, r, err)
		}
	}
}

// Show only the application's own text, never a wrapper's diagnostics.
func inputMessage(err error, allowed ...error) string {
	if report.Single(err) {
		for _, problem := range allowed {
			if errors.Is(err, problem) {
				return problem.Error()
			}
		}
	}
	return ""
}

func roomActionFailure(w http.ResponseWriter, r *http.Request, err error) {
	message := inputMessage(err, chat.ErrBoost, chat.ErrBody, chat.ErrFile, chat.ErrInvolvement, chat.ErrSearch)
	switch {
	case report.Single(err) && errors.Is(err, errMessageFields):
		http.Error(w, errMessageFields.Error(), http.StatusBadRequest)
	case report.Single(err) && errors.Is(err, chat.ErrForbidden):
		http.Error(w, "Forbidden", 403)
	case message != "":
		http.Error(w, message, 422)
	default:
		web.Failure(w, r, err)
	}
}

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
	account, err := chat.Accounts.Find(r.Context(), a.db, 1)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p := page{Rooms: rooms, Name: s.User.Name, CanCreate: account.CanCreateRooms(*s.User)}
	if id == 0 {
		p.writeRoom(w, r)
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
	p.DraftScope = fmt.Sprintf("%x", sha256.Sum256([]byte("campfire/drafts/"+s.TokenDigest)))
	p.Viewer = *s.User
	flags, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(s.UserID),
		chat.Memberships.UnreadAt.IsNotNull().Or(chat.Memberships.Involvement.Eq("invisible"))).All(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p.Unread = make(map[int64]bool)
	hidden := make(map[int64]bool)
	for _, m := range flags {
		if m.Involvement == "invisible" {
			hidden[m.RoomID] = true
		}
		p.Unread[m.RoomID] = m.UnreadAt != nil
	}
	// Hidden rooms are still accessible through a permalink or search.
	p.Rooms = slices.DeleteFunc(p.Rooms, func(room chat.Room) bool { return hidden[room.ID] })
	if err := p.loadMessages(r, a.db); err != nil {
		roomActionFailure(w, r, err)
		return
	}
	p.Manage = p.Room.ManagedBy(*s.User)
	cookie(w, r, "last_room", strconv.FormatInt(id, 10), 20*365*24*3600)
	err = p.prepareBodies(r.Context(), a.db, a.links)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p.writeRoom(w, r)
}

func (a *app) avatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	id := s.UserID
	if key := r.PathValue("user"); key != "me" {
		var ok bool
		id, ok = a.mentionID(key)
		if !ok {
			http.NotFound(w, r)
			return
		}
	}
	avatar := chat.Avatars.Where(chat.Avatars.UserID.Eq(id))
	data, err := record.Pick(r.Context(), a.db, chat.Avatars.Data.SelectFrom(avatar))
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
	w.Write(data)
}
