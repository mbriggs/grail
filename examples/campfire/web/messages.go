package web

import (
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"grail/examples/campfire/chat"
	"grail/record"
	"grail/web"
)

type conversation struct {
	Viewer                     chat.User
	Messages                   []chat.Message
	Cursor                     chat.Cursor
	Older, Newer, Last, Anchor int64
	Unread                     map[int64]bool
	Live                       bool
}

func (a *app) messageRoutes(mux *http.ServeMux) {
	for _, pattern := range []string{
		"GET /rooms/{id}/messages", "POST /rooms/{id}/messages",
		"GET /rooms/{id}/messages/{message}", "GET /rooms/{id}/messages/{message}/edit",
		"PATCH /rooms/{id}/messages/{message}", "PUT /rooms/{id}/messages/{message}",
		"DELETE /rooms/{id}/messages/{message}",
	} {
		mux.HandleFunc(pattern, a.authenticated(a.message))
	}
	mux.HandleFunc("GET /rooms/{id}/messages/{message}/attachment", a.authenticated(a.file(false)))
	mux.HandleFunc("GET /rooms/{id}/messages/{message}/preview", a.authenticated(a.file(true)))
	mux.HandleFunc("POST /rooms/{id}/read", a.authenticated(a.read))
}

func messageFailure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, chat.ErrForbidden):
		http.Error(w, "Forbidden", 403)
	case errors.Is(err, chat.ErrBody), errors.Is(err, chat.ErrFile):
		http.Error(w, err.Error(), 422)
	default:
		web.Failure(w, r, err)
	}
}

func (a *app) read(w http.ResponseWriter, r *http.Request, s chat.Session) {
	id, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	last, err := strconv.ParseInt(r.PostForm.Get("last_id"), 10, 64)
	if err != nil || last < 0 {
		http.Error(w, "Invalid message.", 400)
		return
	}
	if err := s.User.Read(r.Context(), a.db, id, last); err != nil {
		web.Failure(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (p *page) loadMessages(r *http.Request, db record.DB) error {
	if raw := r.PathValue("anchor"); raw != "" {
		found, err := p.loadAnchored(r, db, raw)
		if err != nil || found {
			return err
		}
	}
	values := r.URL.Query()
	p.Cursor.Search = strings.TrimSpace(values.Get("q"))
	for key, dst := range map[string]*int64{"before": &p.Cursor.Before, "after": &p.Cursor.After} {
		raw := values.Get(key)
		if raw == "" {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return pgx.ErrNoRows
		}
		*dst = n
	}
	messages, err := p.Viewer.MessagesPage(r.Context(), db, p.Room.ID, p.Cursor)
	if err != nil {
		return err
	}
	p.Messages = messages
	if len(messages) == 0 {
		return nil
	}
	p.Last = messages[len(messages)-1].ID
	if p.Cursor.After != 0 || len(messages) == chat.PageSize {
		p.Older = messages[0].ID
	}
	if p.Cursor.Before != 0 || p.Cursor.After != 0 && len(messages) == chat.PageSize {
		p.Newer = p.Last
	}
	return nil
}

func (p *page) loadAnchored(r *http.Request, db record.DB, raw string) (bool, error) {
	anchor, _ := strconv.ParseInt(raw, 10, 64)
	message, err := p.Viewer.MessageIn(r.Context(), db, p.Room.ID, anchor)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	before, err := p.Viewer.MessagesPage(r.Context(), db, p.Room.ID, chat.Cursor{Before: anchor})
	if err != nil {
		return false, err
	}
	after, err := p.Viewer.MessagesPage(r.Context(), db, p.Room.ID, chat.Cursor{After: anchor})
	if err != nil {
		return false, err
	}
	p.Messages = append(append(before, message), after...)
	p.Anchor = anchor
	if len(before) == chat.PageSize {
		p.Older = before[0].ID
	}
	if len(after) == chat.PageSize {
		p.Newer = after[len(after)-1].ID
	}
	return true, nil
}

const streamType = "text/vnd.turbo-stream.html"

// Ordinary browser requests retain the HTML redirect. Opt in to Turbo
// responses only when the client explicitly prefers the stream format.
func prefersStream(r *http.Request) bool {
	best := 0.0
	stream := false
	for _, item := range strings.Split(strings.Join(r.Header.Values("Accept"), ","), ",") {
		typ, params, err := mime.ParseMediaType(strings.TrimSpace(item))
		if err != nil || (typ != streamType && typ != "text/html") {
			continue
		}
		q := 1.0
		if raw, ok := params["q"]; ok {
			q, err = strconv.ParseFloat(raw, 64)
			if err != nil || q > 1 {
				continue
			}
		}
		if q > best {
			best = q
			stream = typ == streamType
		}
	}
	return stream
}

func writeChange(w http.ResponseWriter, r *http.Request, action string, id int64, msg chat.Message) {
	html, err := renderChange(action, id, msg)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", streamType+"; charset=utf-8")
	w.Write([]byte(html))
}

func (a *app) message(w http.ResponseWriter, r *http.Request, s chat.Session) {
	ctx := r.Context()
	roomID, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	roomPath := web.Paths("/rooms").Show(roomID)
	var id int64
	if raw := r.PathValue("message"); raw != "" {
		id, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
	}
	switch r.Method {
	case "POST", "PATCH", "PUT":
		var post chat.Post
		post, err = postParams(r)
		if err != nil {
			break
		}
		if id == 0 {
			var created chat.Message
			created, err = s.User.Post(ctx, a.db, roomID, post)
			if err == nil && prefersStream(r) {
				created.Creator = s.User
				writeChange(w, r, "append", created.ID, created)
				return
			}
		} else {
			err = s.User.ReviseMessage(ctx, a.db, roomID, id, post)
			roomPath = r.URL.Path
		}
	case "DELETE":
		err = s.User.DeleteMessage(ctx, a.db, roomID, id)
		if err == nil && prefersStream(r) {
			writeChange(w, r, "remove", id, chat.Message{})
			return
		}
	default:
		p := page{conversation: conversation{Viewer: *s.User}, Room: chat.Room{ID: roomID}}
		if id == 0 {
			if _, err := s.User.AccessibleRooms().Where(chat.Rooms.ID.Eq(roomID)).First(ctx, a.db); err != nil {
				web.Failure(w, r, err)
				return
			}
			if err := p.loadMessages(r, a.db); err != nil {
				web.Failure(w, r, err)
				return
			}
			if len(p.Messages) == 0 {
				w.WriteHeader(204)
				return
			}
			p.render(w, r, "timeline", 200)
			return
		}
		msg, err := s.User.MessageIn(ctx, a.db, roomID, id)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		name := "single"
		if strings.HasSuffix(r.URL.Path, "/edit") {
			if !msg.ManagedBy(*s.User) {
				messageFailure(w, r, chat.ErrForbidden)
				return
			}
			name = "editMessage"
		}
		p.Messages = []chat.Message{msg}
		p.render(w, r, name, 200)
		return
	}
	if err != nil {
		messageFailure(w, r, err)
		return
	}
	http.Redirect(w, r, roomPath, 302)
}
