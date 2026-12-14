package web

import (
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"grail/examples/campfire/chat"
	"grail/record"
	"grail/web"
)

type conversation struct {
	Images                     emojiImages
	Viewer                     chat.User
	Messages                   []chat.Message
	Cursor                     chat.Cursor
	Older, Newer, Last, Anchor int64
	Unread                     map[int64]bool
	Live                       bool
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
	messages.Resources("boosts", "boost", web.Actions{
		Create: a.onMessage(a.createBoost), Destroy: a.onMessage(a.destroyBoost),
	})
	messages.Resource("attachment", web.Actions{Show: a.onMessage(a.file(false))})
	messages.Resource("preview", web.Actions{Show: a.onMessage(a.file(true))})
	rooms.Member("POST", "read", a.inRoom(a.read))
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
	p.Cursor.Search = values.Get("q")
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
	messages, err := p.Viewer.MessagesAround(r.Context(), db, p.Room.ID, anchor)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p.Messages = messages
	p.Anchor = anchor
	index := slices.IndexFunc(messages, func(m chat.Message) bool { return m.ID == anchor })
	if index == chat.PageSize {
		p.Older = messages[0].ID
	}
	if len(messages)-index-1 == chat.PageSize {
		p.Newer = messages[len(messages)-1].ID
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

func (a *app) writeChange(w http.ResponseWriter, r *http.Request, action string, id int64, msg chat.Message) {
	html, err := renderChange(r.Context(), a.db, action, id, msg)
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
	a.renderMessages(w, r, p, "timeline")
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
		a.writeChange(w, r, "append", created.ID, created)
	} else {
		http.Redirect(w, r, web.Paths("/rooms").Show(q.roomID), 302)
	}
	return nil
}

func (a *app) updateMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	post, err := postParams(r)
	if err == nil {
		err = q.user.ReviseMessage(r.Context(), a.db, q.roomID, q.messageID, post)
	}
	if errors.Is(err, chat.ErrBody) || errors.Is(err, chat.ErrFile) {
		return a.renderEdit(w, r, q, err)
	}
	if err != nil {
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
		a.writeChange(w, r, "remove", q.messageID, chat.Message{})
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
	a.renderMessages(w, r, q.page(msg), "single")
	return nil
}

func (a *app) editMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	return a.renderEdit(w, r, q, nil)
}

func (a *app) renderEdit(w http.ResponseWriter, r *http.Request, q messageRequest, invalid error) error {
	msg, err := q.user.MessageIn(r.Context(), a.db, q.roomID, q.messageID)
	if err != nil {
		return err
	}
	if !msg.ManagedBy(*q.user) {
		return chat.ErrForbidden
	}
	p := q.page(msg)
	status := http.StatusOK
	if invalid != nil {
		status = http.StatusUnprocessableEntity
		p.Alert = invalid.Error()
		// Rejected edits are plain text. Never pass submitted markup through
		// the cached presentation of the saved message.
		p.Messages[0].Body = r.PostForm.Get("message[body]")
		p.Messages[0].BodyHtml = ""
	}
	name := "editMessage"
	w.Header().Add("Vary", "Turbo-Frame")
	if r.Header.Get("Turbo-Frame") == "edit_message_"+strconv.FormatInt(msg.ID, 10) {
		name = "editFrame"
	}
	p.render(w, r, name, status)
	return nil
}

func (q messageRequest) page(msg chat.Message) page {
	return page{conversation: conversation{Viewer: *q.user, Messages: []chat.Message{msg}}, Room: chat.Room{ID: q.roomID}}
}

func (a *app) createBoost(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	if err := q.user.BoostMessage(r.Context(), a.db, q.roomID, q.messageID, r.PostFormValue("boost[content]")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *app) destroyBoost(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	id, err := strconv.ParseInt(r.PathValue("boost"), 10, 64)
	if err != nil {
		return pgx.ErrNoRows
	}
	if err := q.user.DeleteBoost(r.Context(), a.db, q.roomID, q.messageID, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
