package web

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// The route supplies the room type. A form cannot promote a direct room.
type RoomForms struct {
	ApplicationController
	Kind string
}

var roomPage = web.Page("rooms/form", (*RoomForms).Form)

func (c RoomForms) actions() web.Actions {
	c.Paths = roomPaths(c.Kind)
	c.Heading = "New chat room"
	methods := web.Methods[*RoomForms]{
		New: roomPage.Run, Edit: (*RoomForms).Edit,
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
		{Before: (*RoomForms).requireRoomID, Except: []string{"New", "Create"}},
	}
}

func (c *RoomForms) requireRoomID(ctx context.Context) (web.Response, error) {
	return c.roomResult(c.RequireID(ctx))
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
	back, err := c.backToRoom(ctx)
	if err != nil {
		return roomForm{}, err
	}
	id := c.ResourceID
	form := roomForm{
		Back: back, Editable: id == 0, Name: "New room",
		Open: c.Kind == chat.Open, Direct: c.Kind == chat.Direct,
		Action: string(c.Paths), Method: "POST",
	}
	if form.Direct && id == 0 && c.Request.Method != http.MethodPost && !c.Query.Has("list") {
		form.Ping = true
		return form, nil
	}
	room, err := chat.RoomForEdit(ctx, c.DB, c.UserID, id, c.Kind)
	if err != nil {
		return roomForm{}, err
	}
	form.People = room.People
	if id != 0 {
		c.Heading = "Edit settings for " + room.Name
		form.Name = room.Name
		form.Action = c.Paths.Show(id)
		form.Method = "PATCH"
		form.Editable = room.CanAdminister && !form.Direct
		form.Deletable = room.CanAdminister
		form.DeletePath = web.Paths("/rooms").Show(id)
		if form.Direct {
			c.Heading = "Edit settings for Ping"
			form.DeletePath = form.Action
		}
	}
	if !form.Direct {
		other := roomPaths(chat.Open)
		if form.Open {
			other = roomPaths(chat.Closed)
		}
		form.SwitchPath = other.New()
		if id != 0 {
			form.SwitchPath = other.Edit(id)
		}
	}
	return form, nil
}

func (c *RoomForms) Destroy(ctx context.Context) (web.Response, error) {
	return c.destroyRoom(ctx, c.ResourceID, c.Kind)
}

func (c *RoomForms) Edit(ctx context.Context) (web.Response, error) {
	return c.roomResult(roomPage.Run(c, ctx))
}

func (c *RoomForms) Show(ctx context.Context) (web.Response, error) {
	room, err := chat.SharedRoom(ctx, c.DB, c.UserID, c.ResourceID)
	if err != nil {
		return c.roomResult(nil, err)
	}
	c.rememberRoom(room.ID)
	return web.RedirectTo(web.Paths("/rooms").Show(room.ID), 302), nil
}

func (c *RoomForms) Save(ctx context.Context) (web.Response, error) {
	change, ok := c.change(c.Request)
	if !ok {
		return web.Head(400), nil
	}
	room, err := change.Save(ctx, c.DB, c.UserID, c.ResourceID)
	if report.IsOnly(err, chat.ErrRoomInput) {
		return c.rejected(ctx, change)
	}
	if err != nil {
		return c.roomResult(nil, err)
	}
	// Skip the redirect through a room the editor can no longer visit.
	if change.Type == chat.Closed && !slices.Contains(change.Users, c.UserID) {
		return c.missingRoom()
	}
	return web.RedirectTo(web.Paths("/rooms").Show(room.ID), 302), nil
}

func (c *RoomForms) rejected(ctx context.Context, change chat.RoomChange) (web.Response, error) {
	form, err := c.Form(ctx)
	if err != nil {
		return c.roomResult(nil, err)
	}
	if !form.Editable {
		return web.Head(403), nil
	}

	form.Name = change.Name
	form.Error = "Choose people who still have access to this account."
	if !form.Direct && strings.TrimSpace(change.Name) == "" {
		form.Error = "Enter a room name."
	} else if change.Type == chat.Closed && len(change.Users) == 0 {
		form.Error = "Choose at least one person for this room."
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
