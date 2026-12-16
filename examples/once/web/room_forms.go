package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// The route supplies the room type. A form cannot promote a direct room.
type RoomForms struct {
	ApplicationController
	Kind string
}

func (c RoomForms) actions(path string) web.Actions {
	c.Paths = web.Paths(path)
	c.Heading = "Room"
	form := web.Page("rooms/form", (*RoomForms).New)
	edit := web.Page("rooms/form", (*RoomForms).Edit)
	methods := web.Methods[*RoomForms]{New: form.Run, Create: (*RoomForms).Create, Edit: edit.Run, Destroy: (*RoomForms).Destroy}
	if c.Kind != domain.Direct {
		methods.Show = (*RoomForms).Show
		methods.Update = (*RoomForms).Update
	}
	c.Views = loadViews(form)
	return web.BindActions(c, methods, web.HTMLOnly)
}

func (*RoomForms) Filters() web.Filters[*RoomForms] {
	return web.Filters[*RoomForms]{{Only: []string{"New", "Create"}, Before: (*RoomForms).allowCreation}}
}

func (c *RoomForms) allowCreation(ctx context.Context) (web.Response, error) {
	if c.Kind == domain.Direct {
		return nil, nil
	}
	ok, err := domain.CanCreateRoom(ctx, c.DB, c.UserID)
	if err == nil && !ok {
		return status(403), nil
	}
	return nil, err
}

type roomForm struct {
	Name, Action, Method        string
	Direct, Editable, Deletable bool
	DeletePath                  string
	People                      []person
}

type person struct {
	ID       int64
	Name     string
	Selected bool
}

func (c *RoomForms) New(ctx context.Context) (roomForm, error) {
	return c.form(ctx, domain.Room{Name: "New room"})
}

func (c *RoomForms) shared(ctx context.Context) (domain.Room, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return domain.Room{}, err
	}
	return domain.SharedRoom(ctx, c.DB, c.UserID, id)
}

func (c *RoomForms) Edit(ctx context.Context) (roomForm, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return roomForm{}, err
	}
	room, allowed, err := domain.RoomForEdit(ctx, c.DB, c.UserID, id, c.Kind)
	if err != nil {
		return roomForm{}, err
	}
	form, err := c.form(ctx, room)
	form.Deletable = allowed
	form.DeletePath = web.Paths("/rooms").Show(id)
	if form.Direct {
		form.DeletePath = c.Paths.Show(id)
	}
	return form, err
}

func (c *RoomForms) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	return c.destroyRoom(ctx, id, c.Kind)
}

func (c *RoomForms) Show(ctx context.Context) (web.Response, error) {
	room, err := c.shared(ctx)
	if err != nil {
		return nil, err
	}
	return c.found(web.Paths("/rooms").Show(room.ID)), nil
}

func (c *RoomForms) form(ctx context.Context, room domain.Room) (roomForm, error) {
	form := roomForm{Editable: room.ID == 0 || c.Kind != domain.Direct, Name: room.Name, Direct: c.Kind == domain.Direct, Action: string(c.Paths), Method: "POST"}
	if room.ID != 0 {
		form.Action = c.Paths.Show(room.ID)
		form.Method = "PATCH"
	}
	if c.Kind == domain.Open {
		return form, nil
	}
	selected := map[int64]bool{c.UserID: true}
	if room.ID != 0 {
		members, err := domain.Memberships.Where(domain.Memberships.RoomID.Eq(room.ID)).All(ctx, c.DB)
		if err != nil {
			return form, err
		}
		for _, m := range members {
			selected[m.UserID] = true
		}
	}
	users, err := domain.Users.Where(domain.Users.Status.Eq("active")).Order(domain.Users.Name.Asc()).All(ctx, c.DB)
	for _, user := range users {
		if form.Direct && room.ID != 0 && !selected[user.ID] {
			continue
		}
		if form.Direct && user.ID == c.UserID && (room.ID == 0 || len(selected) > 1) {
			continue
		}
		form.People = append(form.People, person{user.ID, user.Name, selected[user.ID]})
	}
	return form, err
}

func (c *RoomForms) Create(ctx context.Context) (web.Response, error) {
	return c.save(ctx, 0)
}

func (c *RoomForms) Update(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	return c.save(ctx, id)
}

func (c *RoomForms) save(ctx context.Context, id int64) (web.Response, error) {
	change, ok := c.change(c.Request)
	if !ok {
		return status(400), nil
	}
	room, err := change.Save(ctx, c.DB, c.UserID, id)
	if report.Single(err) {
		switch {
		case errors.Is(err, domain.ErrForbidden):
			return status(403), nil
		case errors.Is(err, domain.ErrRoomInput):
			return status(422), nil
		}
	}
	if err != nil {
		return nil, err
	}
	return c.found(web.Paths("/rooms").Show(room.ID)), nil
}

func (c *RoomForms) change(r *http.Request) (domain.RoomChange, bool) {
	change := domain.RoomChange{Type: c.Kind}
	if r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return change, false
	}
	if c.Kind != domain.Direct {
		name, err := params.Scalar[string](r.PostForm["room[name]"])
		if err != nil {
			return change, false
		}
		change.Name = name
	}
	for _, v := range r.PostForm["user_ids[]"] {
		id, err := params.Scalar[int64]([]string{v})
		if err != nil || id <= 0 {
			return change, false
		}
		change.Users = append(change.Users, id)
	}
	return change, true
}
