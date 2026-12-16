package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

func (a *app) sharedRoom(w http.ResponseWriter, r *http.Request, s chat.Session) {
	id, err := web.ID(r)
	if err == nil {
		_, err = s.User.AccessibleRooms().Where(chat.Rooms.ID.Eq(id), chat.Rooms.Kind.In("open", "closed")).First(r.Context(), a.db)
	}
	roomResult(w, r, id, err)
}

func roomResult(w http.ResponseWriter, r *http.Request, id int64, err error) {
	response, err := roomResponse(r, id, err)
	if err == nil {
		err = response(w)
	}
	if err != nil {
		web.Failure(w, r, err)
	}
}

func roomResponse(r *http.Request, id int64, err error) (web.Response, error) {
	target := "/"
	switch {
	case err != nil && !report.Single(err):
		return nil, err
	case errors.Is(err, chat.ErrForbidden):
		return errorResponse(403, "Forbidden"), nil
	case errors.Is(err, chat.ErrRoom):
		return errorResponse(422, chat.ErrRoom.Error()), nil
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, err
	case id != 0:
		target = web.Paths("/rooms").Show(id)
	}
	return func(w http.ResponseWriter) error { return web.Redirect(w, r, target, http.StatusFound) }, nil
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
			a.renderRoomForm(w, r, *s.User, id, kind, nil, nil)
			return
		}
		input, err := bindRoom(r, kind)
		if err != nil {
			http.Error(w, "Invalid room parameters.", http.StatusBadRequest)
			return
		}
		var room chat.Room
		if kind == "direct" {
			room, err = s.User.Direct(r.Context(), a.db, input.Members...)
		} else {
			room, err = input.Save(r.Context(), a.db, *s.User, id)
		}
		var issues model.Errors[chat.Room]
		if report.Single(err) && (errors.Is(err, chat.ErrRoom) || errors.As(err, &issues)) {
			a.renderRoomForm(w, r, *s.User, id, kind, input.Members, err)
			return
		}
		roomResult(w, r, room.ID, err)
	}
}

func bindRoom(r *http.Request, kind string) (chat.SharedRoom, error) {
	values := r.PostForm
	input := chat.SharedRoom{Kind: kind}
	if kind != "direct" {
		if invalidScalars(r, "room[name]") {
			return input, errors.New("invalid room name")
		}
		input.Name = values.Get("room[name]")
	}
	if kind != "open" {
		if r.MultipartForm != nil && len(r.MultipartForm.File["user_ids[]"]) != 0 {
			return input, errors.New("unexpected member file")
		}
		for _, raw := range values["user_ids[]"] {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 1 {
				return input, errors.New("invalid member")
			}
			input.Members = append(input.Members, n)
		}
	}
	return input, nil
}

func (a *app) renderRoomForm(w http.ResponseWriter, r *http.Request, u chat.User, id int64, kind string, selected []int64, rejected error) {
	// Reload authorized candidates after rollback. The submitted IDs only
	// control check marks on those candidates, never who appears in the form.
	p, err := a.editRoom(r, u, id, kind)
	if err != nil {
		roomResult(w, r, 0, err)
		return
	}
	status := http.StatusOK
	var submitted url.Values
	var invalid model.Errors[chat.Room]
	if rejected != nil {
		status = http.StatusUnprocessableEntity
		submitted = r.PostForm
		if !errors.As(rejected, &invalid) {
			invalid.AddBase("members", "Choose valid members.")
		}
	}
	editingMembers := kind == "closed" && id != 0
	if editingMembers && rejected == nil {
		members := chat.Rooms.Memberships.For(p.Room)
		selected, err = record.Pluck(r.Context(), a.db, chat.Memberships.UserID.SelectFrom(members))
		if err != nil {
			roomResult(w, r, 0, err)
			return
		}
	}
	p.Selected = make(map[int64]bool, len(selected))
	for _, n := range selected {
		p.Selected[n] = true
	}
	if editingMembers {
		// Keep the directory order within each group, including after a 422.
		slices.SortStableFunc(p.People, func(a, b chat.Person) int {
			if p.Selected[a.ID] == p.Selected[b.ID] {
				return 0
			}
			if p.Selected[a.ID] {
				return -1
			}
			return 1
		})
	}
	p.RoomForm = web.NewForm[chat.Room]("room", web.Paths("/rooms/"+kind+"s"), id, submitted)
	if kind != "direct" {
		web.Text(&p.RoomForm, chat.Rooms.Name, "Room name", p.Room.Name)
	}
	p.RoomForm.Valid(invalid)
	p.render(w, r, "roomForm", status)
}

func (a *app) editRoom(r *http.Request, u chat.User, id int64, kind string) (page, error) {
	ctx := r.Context()
	p := page{Room: chat.Room{Kind: kind, Name: "New room"}}
	p.Viewer = u
	if id == 0 {
		if err := a.authorizeRoomCreate(ctx, u, kind); err != nil {
			return p, err
		}
		if kind == "direct" && r.Method != "POST" && r.URL.Query().Get("list") != "1" {
			p.SearchPeople = true
			return p, nil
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
		members := chat.Rooms.UsersThroughMemberships.For(room)
		p.People, err = record.Scan[chat.Person](ctx, a.db, members.Query().Project(chat.Users.ID, chat.Users.Name).Order(chat.Users.Name.Asc()))
		return p, err
	}
	return a.loadRoomCandidates(ctx, u, kind, p)
}

func (a *app) authorizeRoomCreate(ctx context.Context, u chat.User, kind string) error {
	if kind == "direct" {
		return nil
	}
	account, err := chat.Accounts.Find(ctx, a.db, 1)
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
	p.People, err = record.Scan[chat.Person](ctx, a.db, users.Query().Project(chat.Users.ID, chat.Users.Name).Order(chat.Users.Name.Lower().Asc(), chat.Users.ID.Asc()))
	return p, err
}
