package web

import (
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
	timelineView view.Entry[*conversation, int64]             = "templates/timeline.view"
	resultsView  view.Entry[*conversation, []chat.Message]    = "templates/results.view"
	changeView   view.Entry[ApplicationHelper, messageChange] = "templates/change.view"
	fileView     view.Entry[ApplicationHelper, fileCard]      = "templates/_file.view"
)

var messageViews = dispatch.Must(view.Load(files, timelineView, resultsView, changeView, fileView))

func (p *page) Timeline() (template.HTML, error) {
	return timelineView.Render(messageViews.Snapshot(), &p.conversation, p.Room.ID)
}

func (p *page) SearchResults() (template.HTML, error) {
	return resultsView.Render(messageViews.Snapshot(), &p.conversation, p.Messages)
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
	Card           *messageCard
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

func (c *conversation) Article(m chat.Message) (messageCard, error) {
	card, err := c.Images.card(m)
	card.Anchor = m.ID == c.Anchor
	card.Editable = m.ManagedBy(c.Viewer)
	return card, err
}
