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
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type roomSettingsController struct {
	ApplicationController
	kind string
	id   int64
}

type roomSettings struct {
	Room         chat.Room
	ViewerID     int64
	SearchPeople bool
	People       []chat.Person
	selected     map[int64]bool
	Form         web.Form[chat.Room]
}

func (p *roomSettings) Direct() bool       { return p.Room.Kind == "direct" }
func (p *roomSettings) Open() bool         { return p.Room.Kind == "open" }
func (p *roomSettings) FilterPeople() bool { return p.Room.Kind == "closed" && len(p.People) > 20 }
func (p *roomSettings) Required(id int64) bool {
	return p.Room.Kind == "closed" && p.Room.ID == 0 && p.ViewerID == id
}
func (p *roomSettings) Selected(id int64) bool { return p.selected[id] }

var roomFields = params.Permit(chat.Rooms.Name).Must()
var roomNameKey = func() string {
	if err := roomFields.Err(); err != nil {
		panic(err)
	}
	key, ok := roomFields.Key(chat.Rooms.Name)
	if !ok {
		panic("missing room name field")
	}
	return key
}()

const settingsView web.View[*roomSettingsController, *roomSettings] = "room_form.html.grail"

var settingsViews = mustViews(web.LoadViews(viewTemplates(), web.WithLayout(settingsView, "layouts/room_settings")))

func (a *app) roomSettings(kind string) web.Actions {
	c := roomSettingsController{ApplicationController: ApplicationController{app: a}, kind: kind}
	c.Views = settingsViews
	methods := web.Methods[*roomSettingsController]{
		New: (*roomSettingsController).Form, Edit: (*roomSettingsController).Form,
		Create: (*roomSettingsController).Save,
	}
	if kind != "direct" {
		methods.Show = (*roomSettingsController).Show
		methods.Update = (*roomSettingsController).Save
	}
	return web.BindActions(c, methods)
}

func (c *roomSettingsController) Show(ctx context.Context) (web.Response, error) {
	_, err := c.session.User.AccessibleRooms().Where(chat.Rooms.ID.Eq(c.id), chat.Rooms.Kind.In("open", "closed")).First(ctx, c.app.db)
	return roomResponse(c.Request, c.id, err)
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

func (c *roomSettingsController) Form(ctx context.Context) (web.Response, error) {
	return c.form(ctx, nil, nil)
}

func (c *roomSettingsController) Save(ctx context.Context) (web.Response, error) {
	r := c.Request
	input, err := bindRoom(r, c.kind)
	if err != nil {
		return badRequest("Invalid room parameters."), nil
	}
	var room chat.Room
	if c.kind == "direct" {
		room, err = c.session.User.Direct(ctx, c.app.db, input.Members...)
	} else {
		room, err = input.Save(ctx, c.app.db, *c.session.User, c.id)
	}
	var issues model.Errors[chat.Room]
	if report.Single(err) && (errors.Is(err, chat.ErrRoom) || errors.As(err, &issues)) {
		return c.form(ctx, input.Members, err)
	}
	return roomResponse(r, room.ID, err)
}

func (*roomSettingsController) Filters() web.Filters[*roomSettingsController] {
	return web.Filters[*roomSettingsController]{{Except: []string{"New", "Create"}, Before: func(c *roomSettingsController, _ context.Context) (web.Response, error) {
		id, err := web.ID(c.Request)
		if err != nil {
			return c.found("/"), nil
		}
		c.id = id
		return nil, nil
	}}}
}

func bindRoom(r *http.Request, kind string) (chat.SharedRoom, error) {
	values := r.PostForm
	input := chat.SharedRoom{Kind: kind}
	if kind != "direct" {
		if invalidScalars(r, roomNameKey) {
			return input, errors.New("invalid room name")
		}
		input.Name = values.Get(roomNameKey)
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

func (c *roomSettingsController) form(ctx context.Context, selected []int64, rejected error) (web.Response, error) {
	r, u := c.Request, *c.session.User
	// Reload authorized candidates after rollback. The submitted IDs only
	// control check marks on those candidates, never who appears in the form.
	p, err := c.app.editRoom(r, u, c.id, c.kind)
	if err != nil {
		return roomResponse(r, 0, err)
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
	editingMembers := c.kind == "closed" && c.id != 0
	if editingMembers && rejected == nil {
		members := chat.Rooms.Memberships.For(p.Room)
		selected, err = record.Pluck(ctx, c.app.db, chat.Memberships.UserID.SelectFrom(members))
		if err != nil {
			return roomResponse(r, 0, err)
		}
	}
	p.selected = make(map[int64]bool, len(selected))
	for _, n := range selected {
		p.selected[n] = true
	}
	if editingMembers {
		// Keep the directory order within each group, including after a 422.
		slices.SortStableFunc(p.People, func(a, b chat.Person) int {
			if p.selected[a.ID] == p.selected[b.ID] {
				return 0
			}
			if p.selected[a.ID] {
				return -1
			}
			return 1
		})
	}
	p.Form = web.Bind(roomFields, web.Paths("/rooms/"+c.kind+"s"), c.id, submitted)
	if c.kind != "direct" {
		web.Text(&p.Form, chat.Rooms.Name, "Room name", p.Room.Name)
	}
	p.Form.Valid(invalid)
	return web.Render(c, "room_form", &p, status), nil
}

func (a *app) editRoom(r *http.Request, u chat.User, id int64, kind string) (roomSettings, error) {
	ctx := r.Context()
	p := roomSettings{Room: chat.Room{Kind: kind, Name: "New room"}}
	p.ViewerID = u.ID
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
	if kind != "direct" && !room.ManagedBy(u) {
		return p, chat.ErrForbidden
	}
	if kind == "direct" {
		members := chat.Rooms.UsersThroughMemberships.For(room)
		p.People, err = record.Scan[chat.Person](ctx, a.db, members.Query().Project(chat.Users.ID, chat.Users.Name).Order(chat.Users.Name.Asc()))
		if len(p.People) > 1 {
			p.People = slices.DeleteFunc(p.People, func(person chat.Person) bool { return person.ID == u.ID })
		}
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

func (a *app) loadRoomCandidates(ctx context.Context, u chat.User, kind string, p roomSettings) (roomSettings, error) {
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
