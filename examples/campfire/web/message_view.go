package web

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"html/template"
	"time"

	"grail/examples/campfire/chat"
	"grail/internal/dispatch"
	"grail/internal/view"
)

// ApplicationHelper has no request state. Broadcasts render with this
// receiver alone, including the nested article and attachment templates.
type ApplicationHelper struct{}

const (
	timelineView view.Entry[*conversation, messageList]       = "templates/timeline.view"
	resultsView  view.Entry[*conversation, messageList]       = "templates/results.view"
	changeView   view.Entry[ApplicationHelper, messageChange] = "templates/change.view"
	fileView     view.Entry[ApplicationHelper, fileCard]      = "templates/_file.view"
)

var articleView = view.Fragment[ApplicationHelper, messageCard]{Entry: "templates/_article.view", Revision: "campfire/article/v1"}
var messageViews = dispatch.Must(view.Load(files, timelineView, resultsView, changeView, fileView, articleView))

type messageList struct {
	Articles []template.HTML
	RoomID   int64
}

func (p *page) Timeline() (template.HTML, error)      { return p.renderList(timelineView) }
func (p *page) SearchResults() (template.HTML, error) { return p.renderList(resultsView) }

func (p *page) renderList(entry view.Entry[*conversation, messageList]) (template.HTML, error) {
	s := messageViews.Snapshot()
	items := make([]template.HTML, len(p.Messages))
	for i, m := range p.Messages {
		card, err := p.Images.card(m)
		if err != nil {
			return "", err
		}
		card.Anchor = m.ID == p.Anchor
		card.Editable = m.ManagedBy(p.Viewer)
		items[i], err = card.render(s, fragments)
		if err != nil {
			return "", err
		}
	}
	return entry.Render(s, &p.conversation, messageList{items, p.Room.ID})
}

func (c *conversation) UnreadFor(id int64) bool { return c.Unread[id] }
func (c *conversation) Paging() bool            { return c.Cursor.Before != 0 || c.Cursor.After != 0 }
func (c *conversation) ShowLatestLink() bool {
	return c.Anchor != 0 || c.Cursor.Search != "" || c.Paging()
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

func renderFile(m chat.Message) (template.HTML, error) {
	return fileView.Render(messageViews.Snapshot(), ApplicationHelper{}, messageFile(m))
}

type messageChange struct {
	Action, Target string
	Article        template.HTML
}

// Keep full message and user records out of the shared render input.
type messageCard struct {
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

func (card messageCard) render(s *view.Snapshot, store view.Store) (template.HTML, error) {
	if card.Editable || card.Anchor {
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
