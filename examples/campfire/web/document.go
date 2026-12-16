package web

import (
	"html/template"
	"io"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/web"
)

type messageDocument struct {
	web.ViewContent
	ApplicationHelper
	web.FormHelpers
	BodyClass string
	Frame     bool
}

type editorData struct {
	fileCard
	Alert, Body string
	Rich        template.HTML
}

type roomLink struct {
	ID                      int64
	Name                    string
	Current, Unread, Closed bool
}

type roomList struct{ Rooms, Directs []roomLink }

func groupRooms(rooms []chat.Room, current int64, unread map[int64]bool) roomList {
	var list roomList
	for _, r := range rooms {
		link := roomLink{ID: r.ID, Name: r.Name, Current: r.ID == current, Unread: unread[r.ID], Closed: r.Kind == "closed"}
		if r.Kind == "direct" {
			list.Directs = append(list.Directs, link)
		} else {
			list.Rooms = append(list.Rooms, link)
		}
	}
	return list
}

type roomScreen struct {
	roomList
	Room                                   chat.Room
	Direct                                 bool
	Name, Stream, DraftScope               string
	Manage, CanCreate, Live, Administrator bool
	ViewerID                               int64
	Timeline                               messageList
	Editor                                 editorData
}

func (r *roomScreen) PageSize() int { return chat.PageSize }

type searchScreen struct {
	List   messageList
	Recent []chat.Search
}

const (
	singleView web.View[*messageDocument, messageList]  = "templates/single.html.grail"
	searchView web.View[*messageDocument, searchScreen] = "templates/searches.html.grail"
	roomView   web.View[*messageDocument, *roomScreen]  = "templates/room.html.grail"
	editView   web.View[*messageDocument, editorData]   = "templates/edit_message.html.grail"
	frameView  web.View[*messageDocument, editorData]   = "templates/_edit_frame.html.grail"
)

func (p *page) single(w io.Writer, s *web.ViewSnapshot) error {
	list, err := p.messageList(s)
	if err != nil {
		return err
	}
	return singleView.Execute(w, s, &messageDocument{BodyClass: "settings"}, list)
}

func (p *page) search(w io.Writer, token string, recent []chat.Search) error {
	s := messageViews.Snapshot()
	list, err := p.messageList(s)
	if err != nil {
		return err
	}
	d := &messageDocument{FormHelpers: web.FormHelpers{Token: token}, BodyClass: "settings searches"}
	return searchView.Execute(w, s, d, searchScreen{list, recent})
}

func (c *roomsController) document(p *page) web.Response {
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		return p.renderRoom(w, c.ViewSnapshot(), web.Token(c.Request))
	}
}

func (p *page) renderRoom(w io.Writer, s *web.ViewSnapshot, token string) error {
	data := roomScreen{
		roomList: groupRooms(p.Rooms, p.Room.ID, p.Unread), Room: p.Room, Direct: p.Room.Kind == "direct",
		Name: p.Name, Stream: p.Stream, DraftScope: p.DraftScope,
		Manage: p.Manage, CanCreate: p.CanCreate, Live: p.Live, Administrator: p.Viewer.Administrator(), ViewerID: p.Viewer.ID,
	}
	if p.Room.ID != 0 {
		data.Editor.RoomID = p.Room.ID
		list, err := p.messageList(s)
		if err != nil {
			return err
		}
		data.Timeline = list
	}
	return roomView.Execute(w, s, &messageDocument{FormHelpers: web.FormHelpers{Token: token}, BodyClass: "rooms"}, &data)
}

func editHTML(snapshot *web.ViewSnapshot, m chat.Message, rich template.HTML, token, alert string, frame bool) (template.HTML, error) {
	entry := editView
	if frame {
		entry = frameView
	}
	d := &messageDocument{FormHelpers: web.FormHelpers{Token: token}, BodyClass: "settings", Frame: frame}
	return entry.Render(snapshot, d, editorData{messageFile(m), alert, m.Body, rich})
}

func writeDocument(w http.ResponseWriter, status int, body template.HTML) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, string(body))
}
