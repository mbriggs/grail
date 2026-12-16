package web

import (
	"context"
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

type messagesController struct {
	ApplicationController
	roomID, messageID int64
}

func (a *app) messageActions() web.Actions {
	c := messagesController{ApplicationController: ApplicationController{app: a}}
	c.Views = messageViews
	return web.BindActions(c, web.Methods[*messagesController]{
		Index: (*messagesController).Index, Create: (*messagesController).Create,
		Show: (*messagesController).Show, Edit: (*messagesController).Edit,
		Update: (*messagesController).Update, Destroy: (*messagesController).Destroy,
	})
}

// Parse path parameters after authentication. Reads scope the message to
// the viewer's rooms. Writes check access again inside their transaction.
func (*messagesController) Filters() web.Filters[*messagesController] {
	return web.Filters[*messagesController]{
		{Before: func(c *messagesController, _ context.Context) (web.Response, error) {
			id, err := web.ID(c.Request)
			c.roomID = id
			return nil, err
		}},
		{Except: []string{"Index", "Create"}, Before: func(c *messagesController, _ context.Context) (web.Response, error) {
			id, err := messageID(c.Request)
			c.messageID = id
			return nil, err
		}},
	}
}

func messageID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("message"), 10, 64)
	if err != nil || id <= 0 {
		return 0, pgx.ErrNoRows
	}
	return id, nil
}

func (a *app) onMessage(next func(http.ResponseWriter, *http.Request, messageRequest) error) http.HandlerFunc {
	return a.inRoom(func(w http.ResponseWriter, r *http.Request, room roomRequest) error {
		id, err := messageID(r)
		if err != nil {
			return err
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

func (a *app) change(r *http.Request, views *web.ViewSnapshot, roomID int64, action string, id int64, msg chat.Message) web.Response {
	return func(w http.ResponseWriter) error {
		w.Header().Add("Vary", "Accept")
		if web.Negotiate(r, web.HTML, web.TurboStream) != web.TurboStream {
			return web.Redirect(w, r, web.Paths("/rooms").Show(roomID), http.StatusFound)
		}
		html, err := renderChange(r.Context(), views, a.db, a.links, action, id, msg)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
		_, err = io.WriteString(w, html)
		return err
	}
}

func (c *messagesController) Index(context.Context) (web.Response, error) {
	return c.app.timeline(c.Request, c.ViewSnapshot(), c.session.User, c.roomID)
}

func (a *app) timeline(r *http.Request, views *web.ViewSnapshot, user *chat.User, roomID int64) (web.Response, error) {
	ok, err := user.AccessibleRooms().Where(chat.Rooms.ID.Eq(roomID)).Exists(r.Context(), a.db)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, pgx.ErrNoRows
	}
	p := page{conversation: conversation{Viewer: *user}, Room: chat.Room{ID: roomID}}
	if err := p.loadMessages(r, a.db); err != nil {
		return roomProblem(err)
	}
	if len(p.Messages) == 0 {
		return func(w http.ResponseWriter) error { w.WriteHeader(http.StatusNoContent); return nil }, nil
	}
	if err := p.prepareBodies(r.Context(), a.db, a.links); err != nil {
		return nil, err
	}
	return p.timelineResponse(r, views)
}

// Revalidate only after resolving authorization, visible mentions and emoji.
// A message timestamp alone misses changes to authors, boosts and controls.
func (p *page) timelineResponse(r *http.Request, s *web.ViewSnapshot) (web.Response, error) {
	timeline, err := timelineFragment.Digest(s)
	if err != nil {
		return nil, err
	}
	article, err := articleView.Digest(s)
	if err != nil {
		return nil, err
	}
	list := p.listMetadata()
	cards := make([]messageCard, len(p.Messages))
	for i, m := range p.Messages {
		cards[i], err = p.articleCard(m, m.ID == p.Anchor, m.ManagedBy(p.Viewer))
		if err != nil {
			return nil, err
		}
	}
	version, err := json.Marshal(struct {
		Timeline, Article string
		List              messageList
		Cards             []messageCard
	}{timeline, article, list, cards})
	if err != nil {
		// PostgreSQL timestamps can exceed JSON's four-digit year limit.
		body, err := p.timelineHTML(s)
		if err != nil {
			return nil, err
		}
		return func(w http.ResponseWriter) error {
			web.ServePrivate(w, r, "text/html; charset=utf-8", []byte(body))
			return nil
		}, nil
	}
	return web.Private(r, "text/html; charset=utf-8", version, func(out io.Writer) error {
		list.Articles = make([]template.HTML, len(cards))
		for i, card := range cards {
			item, err := card.render(s, fragments)
			if err != nil {
				return err
			}
			list.Articles[i] = item
		}
		return timelineView.Execute(out, s, ApplicationHelper{}, list)
	}), nil
}

func (c *messagesController) Create(ctx context.Context) (web.Response, error) {
	post, err := c.app.postParams(c.Request)
	if err != nil {
		return roomProblem(err)
	}
	created, err := c.session.User.Post(ctx, c.app.db, c.roomID, post)
	if err != nil {
		return roomProblem(err)
	}
	created.Creator = c.session.User
	created.Boosts = []chat.Boost{}
	return c.app.change(c.Request, c.ViewSnapshot(), c.roomID, "append", created.ID, created), nil
}

func (c *messagesController) Update(ctx context.Context) (web.Response, error) {
	post, err := c.app.postParams(c.Request)
	if err == nil {
		err = c.session.User.ReviseMessage(ctx, c.app.db, c.roomID, c.messageID, post)
	}
	if alert := inputMessage(err, chat.ErrBody, chat.ErrFile); alert != "" {
		return c.edit(ctx, alert)
	}
	if err != nil {
		return roomProblem(err)
	}
	return c.found(c.Request.URL.EscapedPath()), nil
}

func (c *messagesController) Destroy(ctx context.Context) (web.Response, error) {
	if err := c.session.User.DeleteMessage(ctx, c.app.db, c.roomID, c.messageID); err != nil {
		return roomProblem(err)
	}
	return c.app.change(c.Request, c.ViewSnapshot(), c.roomID, "remove", c.messageID, chat.Message{}), nil
}

func (c *messagesController) Show(ctx context.Context) (web.Response, error) {
	msg, err := c.session.User.MessageIn(ctx, c.app.db, c.roomID, c.messageID)
	if err != nil {
		return roomProblem(err)
	}
	p := page{conversation: conversation{Viewer: *c.session.User, Messages: []chat.Message{msg}}, Room: chat.Room{ID: c.roomID}}
	if err := p.prepareBodies(ctx, c.app.db, c.app.links); err != nil {
		return nil, err
	}
	c.Header().Set("Content-Type", "text/html; charset=utf-8")
	return func(w http.ResponseWriter) error { return p.single(w, c.ViewSnapshot()) }, nil
}

func (c *messagesController) Edit(ctx context.Context) (web.Response, error) {
	return c.edit(ctx, "")
}

func (c *messagesController) edit(ctx context.Context, alert string) (web.Response, error) {
	r := c.Request
	msg, err := c.session.User.MessageIn(ctx, c.app.db, c.roomID, c.messageID)
	if err != nil {
		return roomProblem(err)
	}
	if !msg.ManagedBy(*c.session.User) {
		return roomProblem(chat.ErrForbidden)
	}
	status := http.StatusOK
	if alert != "" {
		status = http.StatusUnprocessableEntity
		// Rejected input is plain text. Do not reuse the saved rich body.
		msg.Body = r.PostForm.Get("message[body]")
		msg.BodyHtml = ""
	}
	frame := r.Header.Get("Turbo-Frame") == "edit_message_"+strconv.FormatInt(msg.ID, 10)
	bodies, err := inlineBodies(ctx, c.app.db, c.app.links, []chat.Message{msg}, nil)
	if err != nil {
		return nil, err
	}
	rich, ok := bodies[msg.ID]
	if !ok {
		rich.HTML = formatted(msg)
	} else {
		msg.Body = rich.Text
	}
	c.Header().Add("Vary", "Turbo-Frame")
	c.Header().Set("Content-Type", "text/html; charset=utf-8")
	return func(w http.ResponseWriter) error {
		w.WriteHeader(status)
		return renderEdit(w, c.ViewSnapshot(), msg, rich.HTML, web.Token(r), alert, frame)
	}, nil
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
