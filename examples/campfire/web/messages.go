package web

import (
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/examples/campfire/chat"

	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/web"
)

type conversation struct {
	ApplicationHelper
	Images                     emojiImages
	inline                     map[int64]richtext.Content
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

func (p *page) loadMessages(r *http.Request, db *pgxpool.Pool) error {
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

func (p *page) loadAnchored(r *http.Request, db *pgxpool.Pool, raw string) (bool, error) {
	anchor, _ := strconv.ParseInt(raw, 10, 64)
	messages, err := p.Viewer.MessagesAround(r.Context(), db, p.Room.ID, anchor)
	if report.Single(err) && errors.Is(err, pgx.ErrNoRows) {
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

func (a *app) writeChange(w http.ResponseWriter, r *http.Request, q roomRequest, action string, id int64, msg chat.Message) error {
	if web.Negotiate(r, web.HTML, web.TurboStream) != web.TurboStream {
		w.Header().Add("Vary", "Accept")
		return web.Redirect(w, r, web.Paths("/rooms").Show(q.roomID), http.StatusFound)
	}
	html, err := renderChange(r.Context(), q.views, a.db, a.links, action, id, msg)
	if err != nil {
		return err
	}
	w.Header().Add("Vary", "Accept")
	w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
	w.Write([]byte(html))
	return nil
}

func (a *app) renderTimeline(r *http.Request, q roomRequest, p *page) (template.HTML, error) {
	if err := p.prepareBodies(r.Context(), a.db, a.links); err != nil {
		return "", err
	}
	return p.renderList(q.views, timelineView)
}

func (a *app) timeline(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	ok, err := q.user.AccessibleRooms().Where(chat.Rooms.ID.Eq(q.roomID)).Exists(r.Context(), a.db)
	if err != nil {
		return err
	}
	if !ok {
		return pgx.ErrNoRows
	}
	p := page{conversation: conversation{Viewer: *q.user}, Room: chat.Room{ID: q.roomID}}
	if err := p.loadMessages(r, a.db); err != nil {
		return err
	}
	if len(p.Messages) == 0 {
		w.WriteHeader(204)
		return nil
	}
	if err := p.prepareBodies(r.Context(), a.db, a.links); err != nil {
		return err
	}
	return p.serveTimeline(w, r, q.views)
}

// Revalidate only after resolving authorization, visible mentions and emoji.
// A message timestamp alone misses changes to authors, boosts and controls.
func (p *page) serveTimeline(w http.ResponseWriter, r *http.Request, s *web.ViewSnapshot) error {
	timeline, err := timelineFragment.Digest(s)
	if err != nil {
		return err
	}
	article, err := articleView.Digest(s)
	if err != nil {
		return err
	}
	list := p.listMetadata()
	cards := make([]messageCard, len(p.Messages))
	for i, m := range p.Messages {
		cards[i], err = p.articleCard(m, m.ID == p.Anchor, m.ManagedBy(p.Viewer))
		if err != nil {
			return err
		}
	}
	version, err := json.Marshal(struct {
		Timeline, Article string
		List              messageList
		Cards             []messageCard
	}{timeline, article, list, cards})
	if err != nil {
		// PostgreSQL timestamps can exceed JSON's four-digit year limit.
		body, err := p.renderList(s, timelineView)
		if err != nil {
			return err
		}
		web.ServePrivate(w, r, "text/html; charset=utf-8", []byte(body))
		return nil
	}
	return web.Send(r.Context(), w, web.Private(r, "text/html; charset=utf-8", version, func(out io.Writer) error {
		list.Articles = make([]template.HTML, len(cards))
		for i, card := range cards {
			item, err := card.render(s, fragments)
			if err != nil {
				return err
			}
			list.Articles[i] = item
		}
		return timelineView.Execute(out, s, ApplicationHelper{}, list)
	}))
}

func (a *app) createMessage(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	post, err := a.postParams(r)
	if err != nil {
		return err
	}
	created, err := q.user.Post(r.Context(), a.db, q.roomID, post)
	if err != nil {
		return err
	}
	created.Creator = q.user
	created.Boosts = []chat.Boost{}
	return a.writeChange(w, r, q, "append", created.ID, created)
}

func (a *app) updateMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	post, err := a.postParams(r)
	if err == nil {
		err = q.user.ReviseMessage(r.Context(), a.db, q.roomID, q.messageID, post)
	}
	if alert := inputMessage(err, chat.ErrBody, chat.ErrFile); alert != "" {
		return a.renderEdit(w, r, q, alert)
	}
	if err != nil {
		return err
	}
	return web.Redirect(w, r, r.URL.EscapedPath(), http.StatusFound)
}

func (a *app) destroyMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	if err := q.user.DeleteMessage(r.Context(), a.db, q.roomID, q.messageID); err != nil {
		return err
	}
	return a.writeChange(w, r, q.roomRequest, "remove", q.messageID, chat.Message{})
}

func (a *app) showMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	msg, err := q.user.MessageIn(r.Context(), a.db, q.roomID, q.messageID)
	if err != nil {
		return err
	}
	p := page{conversation: conversation{Viewer: *q.user, Messages: []chat.Message{msg}}, Room: chat.Room{ID: q.roomID}}
	body, err := a.renderTimeline(r, q.roomRequest, &p)
	if err != nil {
		return err
	}
	return web.Send(r.Context(), w, func(out http.ResponseWriter) error {
		out.Header().Set("Content-Type", "text/html; charset=utf-8")
		return pages.ExecuteTemplate(out, "single", struct {
			Room     chat.Room
			Timeline template.HTML
		}{p.Room, body})
	})
}

func (a *app) editMessage(w http.ResponseWriter, r *http.Request, q messageRequest) error {
	return a.renderEdit(w, r, q, "")
}

func (a *app) renderEdit(w http.ResponseWriter, r *http.Request, q messageRequest, alert string) error {
	msg, err := q.user.MessageIn(r.Context(), a.db, q.roomID, q.messageID)
	if err != nil {
		return err
	}
	if !msg.ManagedBy(*q.user) {
		return chat.ErrForbidden
	}
	status := http.StatusOK
	if alert != "" {
		status = http.StatusUnprocessableEntity
		// Rejected input is plain text. Do not reuse the saved rich body.
		msg.Body = r.PostForm.Get("message[body]")
		msg.BodyHtml = ""
	}
	frame := r.Header.Get("Turbo-Frame") == "edit_message_"+strconv.FormatInt(msg.ID, 10)
	bodies, err := inlineBodies(r.Context(), a.db, a.links, []chat.Message{msg}, nil)
	if err != nil {
		return err
	}
	rich, ok := bodies[msg.ID]
	if !ok {
		rich.HTML = formatted(msg)
	} else {
		msg.Body = rich.Text
	}
	body, err := editHTML(q.views, msg, rich.HTML, web.Token(r), alert, frame)
	if err != nil {
		return err
	}
	w.Header().Add("Vary", "Turbo-Frame")
	writeDocument(w, status, body)
	return nil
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
