package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// The route supplies the room type. A form cannot promote a direct room.
type RoomForms struct {
	ApplicationController
	Kind string
}

var roomPage = web.Page("rooms/form", (*RoomForms).Form).WithLayout("layouts/panel")

func (c RoomForms) actions() web.Actions {
	c.Paths = roomPaths(c.Kind)
	c.Heading = "New chat room"
	methods := web.Methods[*RoomForms]{
		New: roomPage.Run, Edit: roomPage.Run,
		Create: (*RoomForms).Save, Destroy: (*RoomForms).Destroy,
	}
	if c.Kind != chat.Direct {
		methods.Show = (*RoomForms).Show
		methods.Update = (*RoomForms).Save
	}
	c.Views = loadViews(roomPage)
	return web.BindActions(c, methods, web.HTMLOnly)
}

func (*RoomForms) Filters() web.Filters[*RoomForms] {
	return web.Filters[*RoomForms]{
		{Before: (*RoomForms).allowCreation, Only: []string{"New", "Create"}},
		{Before: (*RoomForms).RequireID, Except: []string{"New", "Create"}},
	}
}

func (c *RoomForms) allowCreation(context.Context) (web.Response, error) {
	if c.Kind != chat.Direct && !c.CanCreateRooms {
		return web.Head(403), nil
	}
	return nil, nil
}

type roomForm struct {
	Back, Name, Action, Method, Error string
	Direct, Open, Editable, Deletable bool
	SwitchPath                        string
	DeletePath                        string
	People                            []chat.RoomPerson
	Ping                              bool
}

func (f roomForm) FilterPeople() bool { return !f.Direct && len(f.People) > 20 }

func (c *RoomForms) Form(ctx context.Context) (roomForm, error) {
	if c.ResourceID == 0 {
		return c.form(ctx, chat.Room{Name: "New room"})
	}
	room, allowed, err := chat.RoomForEdit(ctx, c.DB, c.UserID, c.ResourceID, c.Kind)
	if err != nil {
		return roomForm{}, err
	}
	c.Heading = "Edit settings for " + room.Name
	if c.Kind == chat.Direct {
		c.Heading = "Edit settings for Ping"
	}
	form, err := c.form(ctx, room)
	form.Editable = allowed && !form.Direct
	form.Deletable = allowed
	form.DeletePath = web.Paths("/rooms").Show(c.ResourceID)
	if form.Direct {
		form.DeletePath = c.Paths.Show(c.ResourceID)
	}
	return form, err
}

func (c *RoomForms) Destroy(ctx context.Context) (web.Response, error) {
	return c.destroyRoom(ctx, c.ResourceID, c.Kind)
}

func (c *RoomForms) Show(ctx context.Context) (web.Response, error) {
	room, err := chat.SharedRoom(ctx, c.DB, c.UserID, c.ResourceID)
	if err != nil {
		return nil, err
	}
	c.rememberRoom(room.ID)
	return c.found(web.Paths("/rooms").Show(room.ID)), nil
}

func (c *RoomForms) form(ctx context.Context, room chat.Room) (roomForm, error) {
	back, err := c.backToRoom(ctx)
	if err != nil {
		return roomForm{}, err
	}
	form := roomForm{Back: back, Editable: room.ID == 0, Open: c.Kind == chat.Open, Name: room.Name, Direct: c.Kind == chat.Direct, Action: string(c.Paths), Method: "POST"}
	if form.Direct && room.ID == 0 && c.Request.Method != http.MethodPost && !c.Query.Has("list") {
		form.Ping = true
		return form, nil
	}
	if room.ID != 0 {
		form.Action = c.Paths.Show(room.ID)
		form.Method = "PATCH"
	}
	if !form.Direct {
		other := roomPaths(chat.Open)
		if form.Open {
			other = roomPaths(chat.Closed)
		}
		form.SwitchPath = other.New()
		if room.ID != 0 {
			form.SwitchPath = other.Edit(room.ID)
		}
	}
	people, err := chat.RoomPeople(ctx, c.DB, c.UserID, room.ID, c.Kind)
	form.People = people
	return form, err
}

func (c *RoomForms) Save(ctx context.Context) (web.Response, error) {
	change, ok := c.change(c.Request)
	if !ok {
		return web.Head(400), nil
	}
	room, err := change.Save(ctx, c.DB, c.UserID, c.ResourceID)
	if report.Single(err) {
		switch {
		case errors.Is(err, accounts.ErrForbidden):
			return web.Head(403), nil
		case errors.Is(err, chat.ErrRoomInput):
			return c.rejected(ctx, change)
		}
	}
	if err != nil {
		return nil, err
	}
	// Skip the redirect through a room the editor can no longer visit.
	if change.Type == chat.Closed && !slices.Contains(change.Users, c.UserID) {
		return c.redirectAlert("/", "Room not found or inaccessible")
	}
	return c.found(web.Paths("/rooms").Show(room.ID)), nil
}

func (c *RoomForms) rejected(ctx context.Context, change chat.RoomChange) (web.Response, error) {
	form, err := c.Form(ctx)
	if err != nil {
		return nil, err
	}
	if !form.Editable {
		return web.Head(403), nil
	}

	form.Name = change.Name
	form.Error = "Choose people who still have access to this account."
	if !form.Direct && strings.TrimSpace(change.Name) == "" {
		form.Error = "Enter a room name."
	}
	selected := make(map[int64]bool, len(change.Users))
	for _, id := range change.Users {
		selected[id] = true
	}
	for i, p := range form.People {
		form.People[i].Selected = selected[p.ID]
	}
	return roomPage.Render(c, form, http.StatusUnprocessableEntity), nil
}

func (c *RoomForms) change(r *http.Request) (chat.RoomChange, bool) {
	change := chat.RoomChange{Type: c.Kind}
	if r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return change, false
	}
	if c.Kind != chat.Direct {
		name, err := params.Scalar[string](r.PostForm["room[name]"])
		if err != nil {
			return change, false
		}
		change.Name = name
	}
	ids, err := web.FormIDs(r, "user_ids[]")
	change.Users = ids
	return change, err == nil
}
