package web

import (
	"html/template"
	"io"
	"net/http"
	"strings"

	"grail/examples/campfire/chat"
	"grail/internal/view"
	"grail/web"
)

type document struct{ view.Content }

// The remaining html/template pages use the same head.
func (d *document) Head(token string) (template.HTML, error) {
	var out strings.Builder
	err := pages.ExecuteTemplate(&out, "documentHead", struct{ Title, Token string }{d.PageTitle(), token})
	return template.HTML(out.String()), err
}

type messageDocument struct {
	document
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

const (
	roomView  view.Entry[*messageDocument, *roomScreen] = "templates/room.html.grail"
	editView  view.Entry[*messageDocument, editorData]  = "templates/edit_message.html.grail"
	frameView view.Entry[*messageDocument, editorData]  = "templates/_edit_frame.html.grail"
)

func messageLayout(entry view.Binding) view.Binding {
	return view.WithLayout(entry, "templates", func(lookup func(string) error) (string, error) {
		const name = "layouts/messages"
		return name, lookup(name)
	})
}

func (p *page) roomHTML(token string) (template.HTML, error) {
	s := messageViews.Snapshot()
	data := roomScreen{
		roomList: groupRooms(p.Rooms, p.Room.ID, p.Unread), Room: p.Room, Direct: p.Room.Kind == "direct",
		Name: p.Name, Stream: p.Stream, DraftScope: p.DraftScope,
		Manage: p.Manage, CanCreate: p.CanCreate, Live: p.Live, Administrator: p.Viewer.Administrator(), ViewerID: p.Viewer.ID,
	}
	if p.Room.ID != 0 {
		data.Editor.RoomID = p.Room.ID
		list, err := p.messageList(s)
		if err != nil {
			return "", err
		}
		data.Timeline = list
	}
	return roomView.Render(s, &messageDocument{FormHelpers: web.FormHelpers{Token: token}, BodyClass: "rooms"}, &data)
}

func editHTML(m chat.Message, rich template.HTML, token, alert string, frame bool) (template.HTML, error) {
	entry := editView
	if frame {
		entry = frameView
	}
	d := &messageDocument{FormHelpers: web.FormHelpers{Token: token}, BodyClass: "settings", Frame: frame}
	return entry.Render(messageViews.Snapshot(), d, editorData{messageFile(m), alert, m.Body, rich})
}

func (p *page) writeRoom(w http.ResponseWriter, r *http.Request) {
	body, err := p.roomHTML(web.Token(r))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	writeDocument(w, http.StatusOK, body)
}

func writeDocument(w http.ResponseWriter, status int, body template.HTML) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, string(body))
}
