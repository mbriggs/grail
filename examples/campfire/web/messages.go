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

type roomRequest struct {
	user   *chat.User
	roomID int64
}

type messageRequest struct {
	roomRequest
	messageID int64
}

func (a *app) messageRoutes(rooms web.Routes) {
	messages := rooms.Resources("messages", "message", web.Actions{
		Index: a.inRoom(a.timeline), Create: a.inRoom(a.createMessage),
		Show: a.onMessage(a.showMessage), Edit: a.onMessage(a.editMessage),
		Update: a.onMessage(a.updateMessage), Destroy: a.onMessage(a.destroyMessage),
	})
	messages.Resource("attachment", web.Actions{Show: a.onMessage(a.file(false))})
	messages.Resource("preview", web.Actions{Show: a.onMessage(a.file(true))})
	rooms.Member("POST", "read", a.inRoom(a.read))
}

func (a *app) inRoom(next func(http.ResponseWriter, *http.Request, roomRequest) error) http.HandlerFunc {
	return a.authenticated(func(w http.ResponseWriter, r *http.Request, s chat.Session) {
		id, err := web.ID(r)
		if err == nil {
			err = next(w, r, roomRequest{s.User, id})
		}
		if err != nil {
			messageFailure(w, r, err)
		}
	})
}

func (a *app) onMessage(next func(http.ResponseWriter, *http.Request, messageRequest) error) http.HandlerFunc {
	return a.inRoom(func(w http.ResponseWriter, r *http.Request, room roomRequest) error {
		id, err := strconv.ParseInt(r.PathValue("message"), 10, 64)
		if err != nil || id <= 0 {
			return pgx.ErrNoRows
		}
		return next(w, r, messageRequest{room, id})
	})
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

func (a *app) read(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	last, err := strconv.ParseInt(r.PostForm.Get("last_id"), 10, 64)
	if err != nil || last < 0 {
		http.Error(w, "Invalid message.", 400)
		return nil
	}
	if err := q.user.Read(r.Context(), a.db, q.roomID, last); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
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

func (a *app) timeline(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	if _, err := q.user.AccessibleRooms().Where(chat.Rooms.ID.Eq(q.roomID)).First(r.Context(), a.db); err != nil {
		return err
	}
	p := page{conversation: conversation{Viewer: *q.user}, Room: chat.Room{ID: q.roomID}}
	if err := p.loadMessages(r, a.db); err != nil {
		return err
	}
	if len(p.Messages) == 0 {
		w.WriteHeader(204)
		return nil
	}
	p.render(w, r, "timeline", 200)
	return nil
}

func (a *app) createMessage(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	post, err := postParams(r)
	if err != nil {
		return err
	}
	created, err := q.user.Post(r.Context(), a.db, q.roomID, post)
	if err != nil {
		return err
	}
	if prefersStream(r) {
		created.Creator = q.user
		writeChange(w, r, "append", created.ID, created)
	} else {
		http.Redirect(w, r, web.Paths("/rooms").Show(q.roomID), 302)
	}
	return nil
}

func (a *app) updateMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	post, err := postParams(r)
	if err != nil {
		return err
	}
	if err := q.user.ReviseMessage(r.Context(), a.db, q.roomID, q.messageID, post); err != nil {
		return err
	}
	http.Redirect(w, r, r.URL.Path, 302)
	return nil
}

func (a *app) destroyMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	if err := q.user.DeleteMessage(r.Context(), a.db, q.roomID, q.messageID); err != nil {
		return err
	}
	if prefersStream(r) {
		writeChange(w, r, "remove", q.messageID, chat.Message{})
	} else {
		http.Redirect(w, r, web.Paths("/rooms").Show(q.roomID), 302)
	}
	return nil
}

func (a *app) showMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	msg, err := q.user.MessageIn(r.Context(), a.db, q.roomID, q.messageID)
	if err != nil {
		return err
	}
	q.render(w, r, msg, "single")
	return nil
}

func (a *app) editMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	msg, err := q.user.MessageIn(r.Context(), a.db, q.roomID, q.messageID)
	if err != nil {
		return err
	}
	if !msg.ManagedBy(*q.user) {
		return chat.ErrForbidden
	}
	q.render(w, r, msg, "editMessage")
	return nil
}

func (q messageRequest) render(w http.ResponseWriter, r *http.Request, msg chat.Message, screen string) {
	p := page{conversation: conversation{Viewer: *q.user, Messages: []chat.Message{msg}}, Room: chat.Room{ID: q.roomID}}
	p.render(w, r, screen, 200)
}
