package web

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"html/template"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/web"
)

// ApplicationHelper has no request state. Broadcasts render with this
// receiver alone, including the nested article and attachment templates.
type ApplicationHelper struct{}

const (
	timelineView web.View[ApplicationHelper, messageList]   = "templates/_timeline.html.grail"
	resultsView  web.View[ApplicationHelper, messageList]   = "templates/results.html.grail"
	changeView   web.View[ApplicationHelper, messageChange] = "templates/change.html.grail"
)

var timelineFragment = web.Fragment[ApplicationHelper, messageList]{Entry: timelineView, Revision: "campfire/timeline/v1"}
var articleView = web.Fragment[ApplicationHelper, messageCard]{Entry: "templates/_article.html.grail", Revision: "campfire/article/v1"}
var messageViews = mustViews(loadMessageViews())

func mustViews(views *web.ViewSet, err error) *web.ViewSet {
	if err != nil {
		panic(err)
	}
	return views
}

func loadMessageViews() (*web.ViewSet, error) {
	return web.LoadViews(files, timelineFragment, resultsView, changeView, articleView,
		web.WithLayout(roomView, "templates/layouts/messages"),
		web.WithLayout(editView, "templates/layouts/messages"), frameView)
}

type messageList struct {
	Articles                   []template.HTML
	RoomID, Older, Newer, Last int64
	Unread, Paging, ShowLatest bool
	Search                     string
}

func (p *page) Timeline() (template.HTML, error) {
	return p.renderList(messageViews.Snapshot(), timelineView)
}
func (p *page) SearchResults() (template.HTML, error) {
	return p.renderList(messageViews.Snapshot(), resultsView)
}

func (p *page) renderList(s *web.ViewSnapshot, entry web.View[ApplicationHelper, messageList]) (template.HTML, error) {
	list, err := p.messageList(s)
	if err != nil {
		return "", err
	}
	return entry.Render(s, ApplicationHelper{}, list)
}

func (p *page) messageList(s *web.ViewSnapshot) (messageList, error) {
	items := make([]template.HTML, len(p.Messages))
	for i, m := range p.Messages {
		var err error
		items[i], err = p.article(s, m, m.ID == p.Anchor, m.ManagedBy(p.Viewer))
		if err != nil {
			return messageList{}, err
		}
	}
	list := p.listMetadata()
	list.Articles = items
	return list, nil
}

func (p *page) listMetadata() messageList {
	paging := p.Cursor.Before != 0 || p.Cursor.After != 0
	return messageList{
		RoomID: p.Room.ID, Older: p.Older, Newer: p.Newer, Last: p.Last,
		Unread: p.Unread[p.Room.ID], Paging: paging, Search: p.Cursor.Search,
		ShowLatest: p.Anchor != 0 || p.Cursor.Search != "" || paging,
	}
}

func (p *conversation) article(s *web.ViewSnapshot, m chat.Message, anchor, editable bool) (template.HTML, error) {
	card, err := p.articleCard(m, anchor, editable)
	if err != nil {
		return "", err
	}
	return card.render(s, fragments)
}

func (p *conversation) articleCard(m chat.Message, anchor, editable bool) (messageCard, error) {
	body, inline := p.inline[m.ID]
	if inline {
		m.Body, m.BodyHtml = "", ""
	}
	card, err := p.Images.card(m)
	if err != nil {
		return messageCard{}, err
	}
	card.Anchor, card.Editable = anchor, editable
	if inline {
		card.Body = p.Images.rich(body.HTML)
		card.OnlyEmoji = p.Images.OnlyEmoji(body.Text)
		card.inline = true
	}
	return card, nil
}

type fileCard struct {
	ID, RoomID, ByteSize int64
	Filename             string
	HasPreview           bool
	UpdatedAt            time.Time
}

func messageFile(m chat.Message) fileCard {
	return fileCard{m.ID, m.RoomID, m.ByteSize, m.Filename, m.HasPreview, m.UpdatedAt}
}

type messageChange struct {
	Action, Target string
	Article        template.HTML
}

// Keep full message and user records out of the shared render input.
type messageCard struct {
	inline bool
	fileCard
	CreatorID                    int64
	CreatorName, ClientMessageID string
	CreatedAt                    time.Time
	Anchor, Editable, OnlyEmoji  bool
	Body                         template.HTML
	Boosts                       []boostCard
}

type boostCard struct {
	ID, BoosterID int64
	Name          string
	OnlyEmoji     bool
	Text          template.HTML
}

func (images emojiImages) card(m chat.Message) (messageCard, error) {
	if m.Creator == nil {
		return messageCard{}, errors.New("message creator was not loaded")
	}
	if m.Boosts == nil {
		return messageCard{}, errors.New("message boosts were not loaded")
	}
	card := messageCard{fileCard: messageFile(m), CreatorID: m.CreatorID, CreatorName: m.Creator.Name, ClientMessageID: m.ClientMessageID, CreatedAt: m.CreatedAt}
	if m.Body != "" {
		card.Body = images.bodyMarkup(m)
		card.OnlyEmoji = images.OnlyEmoji(m.Body)
	}
	card.Boosts = make([]boostCard, len(m.Boosts))
	for i, b := range m.Boosts {
		if b.Booster == nil {
			return messageCard{}, errors.New("message booster was not loaded")
		}
		card.Boosts[i] = boostCard{b.ID, b.BoosterID, b.Booster.Name, images.OnlyEmoji(b.Content), images.Text(b.Content)}
	}
	return card, nil
}

func (card messageCard) render(s *web.ViewSnapshot, store web.FragmentStore) (template.HTML, error) {
	if card.Editable || card.Anchor || card.inline {
		return articleView.Render(s, ApplicationHelper{}, card)
	}
	// Include all display values. SQL writers can change names, boosts and
	// attachments without touching the message timestamp.
	data, err := json.Marshal(card)
	if err != nil {
		return articleView.Render(s, ApplicationHelper{}, card)
	}
	key := sha256.Sum256(data)
	return articleView.Cached(s, store, string(key[:]), card)
}
