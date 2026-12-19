package rooms

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// The route supplies the room type. A form cannot promote a direct room.
type RoomFormsController struct {
	BaseController
	Kind   string
	roomID int64
}

var roomPage = web.Page("rooms/form", (*RoomFormsController).Form)

func (c RoomFormsController) actions() web.Actions {
	c.Paths = helpers.RoomForms(c.Kind)
	c.Heading = "New chat room"
	methods := web.Methods[*RoomFormsController]{
		New: roomPage.Run, Edit: (*RoomFormsController).Edit,
		Create: (*RoomFormsController).Save, Destroy: (*RoomFormsController).Destroy,
	}
	if c.Kind != chat.Direct {
		methods.Show = (*RoomFormsController).Show
		methods.Update = (*RoomFormsController).Save
	}
	c.LoadViews(roomPage)
	return web.BindActions(c, methods, web.HTMLOnly)
}

func (*RoomFormsController) Filters() web.Filters[*RoomFormsController] {
	return web.Filters[*RoomFormsController]{
		{Before: (*RoomFormsController).allowCreation, Only: []string{"New", "Create"}},
		{Before: (*RoomFormsController).requireRoomID, Except: []string{"New", "Create"}},
	}
}

func (c *RoomFormsController) requireRoomID(context.Context) (web.Response, error) {
	var err error
	c.roomID, err = web.ID(c.Request)
	return c.roomResult(nil, err)
}

func (c *RoomFormsController) allowCreation(context.Context) (web.Response, error) {
	if c.Kind != chat.Direct && !c.CanCreateRooms {
		return web.Head(403), nil
	}
	return nil, nil
}

type roomForm struct {
	web.FormTarget
	Back, Name, Error      string
	Direct, Open, Editable bool
	SwitchPath             string
	DeletePath             string
	People                 []chat.RoomPerson
	Ping                   bool
}

func (f roomForm) FilterPeople() bool { return !f.Direct && len(f.People) > 20 }

func (c *RoomFormsController) Form(ctx context.Context) (roomForm, error) {
	back, err := c.BackToRoom(ctx)
	if err != nil {
		return roomForm{}, err
	}
	id := c.roomID
	form := roomForm{
		Back: back, Editable: id == 0, Name: "New room",
		Open: c.Kind == chat.Open, Direct: c.Kind == chat.Direct,
		FormTarget: c.Paths.Form(id),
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
		form.Editable = room.CanAdminister && !form.Direct
		if form.Editable {
			form.DeletePath = paths.Room(id)
		}
	}
	if !form.Direct {
		other := helpers.RoomForms(chat.Open)
		if form.Open {
			other = helpers.RoomForms(chat.Closed)
		}
		form.SwitchPath = other.New()
		if id != 0 {
			form.SwitchPath = other.Edit(id)
		}
	}
	return form, nil
}

func (c *RoomFormsController) Destroy(ctx context.Context) (web.Response, error) {
	return c.destroyRoom(ctx, c.roomID, c.Kind)
}

func (c *RoomFormsController) Edit(ctx context.Context) (web.Response, error) {
	return c.roomResult(roomPage.Run(c, ctx))
}

func (c *RoomFormsController) Show(ctx context.Context) (web.Response, error) {
	room, err := chat.SharedRoom(ctx, c.DB, c.UserID, c.roomID)
	if err != nil {
		return c.roomResult(nil, err)
	}
	c.rememberRoom(room.ID)
	return web.RedirectTo(paths.Room(room.ID), 302), nil
}

func (c *RoomFormsController) roomChange() (chat.RoomChange, bool) {
	r := c.Request
	ids, err := web.FormIDs(r, "user_ids[]")
	if err != nil {
		return chat.RoomChange{}, false
	}
	change := chat.RoomChange{Type: c.Kind, Users: ids}
	if c.Kind == chat.Direct {
		return change, r.MultipartForm == nil || len(r.MultipartForm.File) == 0
	}
	change.Name, err = web.ParamText(r, "room[name]")
	return change, err == nil
}

func (c *RoomFormsController) Save(ctx context.Context) (web.Response, error) {
	change, ok := c.roomChange()
	if !ok {
		return web.Head(400), nil
	}
	room, err := change.Save(ctx, c.DB, c.UserID, c.roomID)
	if report.IsOnly(err, chat.ErrRoomInput) {
		return c.rejected(ctx, change, err)
	}
	if err != nil {
		return c.roomResult(nil, err)
	}
	// Skip the redirect through a room the editor can no longer visit.
	if change.Type == chat.Closed && !slices.Contains(change.Users, c.UserID) {
		return c.missingRoom()
	}
	return web.RedirectTo(paths.Room(room.ID), 302), nil
}

func (c *RoomFormsController) rejected(ctx context.Context, change chat.RoomChange, cause error) (web.Response, error) {
	form, err := c.Form(ctx)
	if err != nil {
		return c.roomResult(nil, err)
	}
	if !form.Editable {
		return web.Head(403), nil
	}

	form.Name = change.Name
	form.Error = "Choose people who still have access to this account."
	if errors.Is(cause, chat.ErrRoomName) {
		form.Error = "Enter a room name."
	} else if errors.Is(cause, chat.ErrEmptyRoom) {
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

func (*RoomFormsController) RoomNameHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Name the room",
		Spanish:    "Nombrar la sala",
		French:     "Nommez la salle",
		Hindi:      "कमरे का नाम दें",
		German:     "Geben Sie dem Raum einen Namen",
		Portuguese: "Dê um nome a essa sala",
		Japanese:   "ルームに名前を付ける",
	}
}
