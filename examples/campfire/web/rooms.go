package web

import (
	"context"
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
	response, err := roomProblem(err)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if err := response(w); err != nil {
		web.Failure(w, r, err)
	}
}

func roomProblem(err error) (web.Response, error) {
	message := inputMessage(err, chat.ErrBoost, chat.ErrBody, chat.ErrFile, chat.ErrInvolvement, chat.ErrSearch)
	switch {
	case report.Single(err) && errors.Is(err, errMessageFields):
		return badRequest(errMessageFields.Error()), nil
	case report.Single(err) && errors.Is(err, chat.ErrForbidden):
		return errorResponse(403, "Forbidden"), nil
	case message != "":
		return errorResponse(422, message), nil
	default:
		return nil, err
	}
}

type roomsController struct{ ApplicationController }

func (c *roomsController) Home(ctx context.Context) (web.Response, error) {
	r := c.Request
	var last int64
	if saved, err := r.Cookie(web.HostCookieName(r, "last_room")); err == nil {
		last, _ = strconv.ParseInt(saved.Value, 10, 64)
	}
	room, err := c.session.User.LandingRoom(ctx, c.app.db, last)
	if report.Single(err) && errors.Is(err, pgx.ErrNoRows) {
		return c.showRooms(ctx, 0)
	}
	if err != nil {
		return nil, err
	}
	return c.found(web.Paths("/rooms").Show(room.ID)), nil
}

func (c *roomsController) Index(ctx context.Context) (web.Response, error) {
	room, err := c.session.User.AccessibleRooms().Last(ctx, c.app.db)
	return roomResponse(c.Request, room.ID, err)
}

func removeRoom(direct bool) func(*roomsController, context.Context) (web.Response, error) {
	return func(c *roomsController, ctx context.Context) (web.Response, error) {
		id, err := web.ID(c.Request)
		if err == nil {
			err = chat.RemoveRoom(ctx, c.app.db, *c.session.User, id, direct)
		}
		return roomResponse(c.Request, 0, err)
	}
}

func (c *roomsController) Show(ctx context.Context) (web.Response, error) {
	r := c.Request
	if anchor := r.PathValue("anchor"); anchor != "" {
		raw, ok := strings.CutPrefix(anchor, "@")
		n, err := strconv.ParseInt(raw, 10, 64)
		if !ok || err != nil || n < 1 {
			return nil, pgx.ErrNoRows
		}
		r.SetPathValue("anchor", raw)
	}
	id, err := web.ID(r)
	if err != nil {
		return c.found("/"), nil
	}
	return c.showRooms(ctx, id)
}

func (c *roomsController) showRooms(ctx context.Context, id int64) (web.Response, error) {
	a, r, s := c.app, c.Request, c.session
	rooms, err := s.User.RoomList(ctx, a.db)
	if err != nil {
		return nil, err
	}
	account, err := chat.Accounts.Find(ctx, a.db, 1)
	if err != nil {
		return nil, err
	}
	p := page{Rooms: rooms, Name: s.User.Name, CanCreate: account.CanCreateRooms(*s.User)}
	if id == 0 {
		return c.document(&p), nil
	}
	for _, room := range rooms {
		if room.ID == id {
			p.Room = room
			break
		}
	}
	if p.Room.ID == 0 {
		return c.found("/"), nil
	}
	p.Live = a.cable != nil
	if p.Live && a.streams != nil {
		p.Stream, err = a.streams.Sign(streamName("Room", id, "messages"), time.Time{})
		if err != nil {
			return nil, err
		}
	}
	p.DraftScope = fmt.Sprintf("%x", sha256.Sum256([]byte("campfire/drafts/"+s.TokenDigest)))
	p.Viewer = *s.User
	flags, err := chat.Memberships.Where(chat.Memberships.UserID.Eq(s.UserID),
		chat.Memberships.UnreadAt.IsNotNull().Or(chat.Memberships.Involvement.Eq("invisible"))).All(ctx, a.db)
	if err != nil {
		return nil, err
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
		return roomProblem(err)
	}
	p.Manage = p.Room.ManagedBy(*s.User)
	cookie(c, r, "last_room", strconv.FormatInt(id, 10), 20*365*24*3600)
	err = p.prepareBodies(ctx, a.db, a.links)
	if err != nil {
		return nil, err
	}
	return c.document(&p), nil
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
