package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/once/opengraph"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/text/cases"
)

type Suggestion struct{ Name, Token string }

type attachmentKeys struct {
	user, emoji *signed.Verifier[string]
	preview     *signed.Verifier[opengraph.Preview]
}

func attachmentSigners(ctx context.Context, db sqlite.DB) (attachmentKeys, error) {
	key, err := MentionKeys.Find(ctx, db, 1)
	if err != nil {
		return attachmentKeys{}, err
	}
	user, err := signed.New[string]("campfire/user", key.Secret)
	if err != nil {
		return attachmentKeys{}, err
	}
	emoji, err := signed.New[string]("campfire/custom-emoji", key.Secret)
	if err != nil {
		return attachmentKeys{}, err
	}
	preview, err := signed.New[opengraph.Preview]("campfire/preview", key.Secret)
	return attachmentKeys{user, emoji, preview}, err
}

func Suggestions(ctx context.Context, db *sql.DB, viewer, room int64, query string) ([]Suggestion, error) {
	if _, err := RoomHeader(ctx, db, viewer, room); err != nil {
		return nil, err
	}
	keys, err := attachmentSigners(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.name FROM users u JOIN memberships m ON u.id=m.user_id
 JOIN memberships viewer ON viewer.room_id=m.room_id AND viewer.user_id=?
 WHERE m.room_id=? AND u.status='active' ORDER BY u.name,u.id`, viewer, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fold := cases.Fold()
	query = fold.String(query)
	var list []Suggestion
	for len(list) < 20 && rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if !strings.Contains(fold.String(name), query) {
			continue
		}
		token, err := keys.user.Sign(strconv.FormatInt(id, 10), time.Time{})
		if err != nil {
			return nil, err
		}
		list = append(list, Suggestion{name, token})
	}
	return list, rows.Err()
}

type EmojiSuggestion struct {
	Emoji
	Token string
}

func (e EmojiSuggestion) Image() template.HTML {
	return emojiImageTag(strconv.FormatInt(e.ID, 10), e.Shortcode())
}

func (e EmojiSuggestion) Attachment() template.HTML {
	return emojiAttachment(strconv.FormatInt(e.ID, 10), e.Shortcode())
}

func EmojiSuggestions(ctx context.Context, db *sql.DB, query string) ([]EmojiSuggestion, error) {
	keys, err := attachmentSigners(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id,name FROM custom_emojis WHERE instr(name,?1)>0
 ORDER BY instr(name,?1)=1 DESC,name LIMIT 20`, strings.ToLower(query))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []EmojiSuggestion
	for rows.Next() {
		var e EmojiSuggestion
		if err := rows.Scan(&e.ID, &e.Name); err != nil {
			return nil, err
		}
		token, err := keys.emoji.Sign(strconv.FormatInt(e.ID, 10), time.Time{})
		if err != nil {
			return nil, err
		}
		// A colon here looks like a URL scheme to the editor sanitizer.
		e.Token = "emoji." + token
		list = append(list, e)
	}
	return list, rows.Err()
}

var ErrBody = errors.New("invalid message body")

// Scan a whole page together. Plain messages need no key or user lookup.
func (cards previews) scan(ctx context.Context, db sqlite.DB, sources []string, archiveHost string) ([]richtext.Document, error) {
	var signers attachmentKeys
	var keyErr error
	load := func() error {
		if signers.user == nil && keyErr == nil {
			signers, keyErr = attachmentSigners(ctx, db)
		}
		return keyErr
	}
	if archiveHost != "" {
		for i, source := range sources {
			if !strings.Contains(source, opengraph.ContentType) {
				continue
			}
			if err := load(); err != nil {
				return nil, err
			}
			converted, err := signers.importCard(archiveHost, source)
			if err != nil {
				return nil, err
			}
			sources[i] = converted
		}
	}
	docs, err := richtext.ScanMany(sources, func(token string) (string, error) {
		if err := load(); err != nil {
			return "", err
		}
		if raw, ok := strings.CutPrefix(token, "emoji."); ok {
			id, err := signers.emoji.Verify(raw)
			return "emoji:" + id, err
		}
		if raw, ok := strings.CutPrefix(token, "preview."); ok {
			card, err := signers.preview.Verify(raw)
			if err != nil {
				return "", err
			}
			if archiveHost != "" {
				card = card.ForHost(archiveHost)
			}
			id := "preview:" + strconv.Itoa(len(cards))
			cards[id] = card
			return id, nil
		}
		return signers.user.Verify(token)
	})
	if keyErr != nil {
		return nil, keyErr
	}
	if err != nil {
		return nil, ErrBody
	}
	return docs, nil
}

func (cards previews) resolve(ctx context.Context, db sqlite.DB, room int64, sources []string, archiveHost string) ([]richtext.Document, map[string]string, error) {
	docs, err := cards.scan(ctx, db, sources, archiveHost)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	labels := map[string]string{}
	for i, doc := range docs {
		docs[i] = doc.WithMissing(missingAttachment)
		for _, id := range doc.References() {
			if card, ok := cards[id]; ok {
				labels[id] = card.Title
				docs[i] = docs[i].WithPlainText(cards.plainText)
			} else {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return docs, labels, nil
	}
	keys, err := json.Marshal(ids)
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.name FROM users u JOIN memberships m ON m.user_id=u.id
 WHERE m.room_id=?1 AND u.status='active' AND u.id IN (SELECT value FROM json_each(?2))
 UNION ALL SELECT 'emoji:'||id, ':'||name||':' FROM custom_emojis
 WHERE id IN (SELECT substr(value,7) FROM json_each(?2) WHERE value GLOB 'emoji:*')`, room, string(keys))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		labels[id] = name
	}
	return docs, labels, rows.Err()
}

func missingAttachment(id string) string {
	if strings.HasPrefix(id, "emoji:") {
		return "☒"
	}
	return "@someone"
}

func emojiImageTag(id, label string) template.HTML {
	alt := template.HTMLEscapeString(label)
	return template.HTML(`<img class="custom-emoji" src="/account/custom_emojis/` + template.HTMLEscapeString(id) + `" alt="` + alt + `" title="` + alt + `" loading="lazy">`)
}

func emojiAttachment(number, label string) template.HTML {
	return emojiImageTag(number, label) + template.HTML(`<span class="for-screen-reader" aria-hidden="true">`+template.HTMLEscapeString(label)+`</span>`)
}

func mention(label string) template.HTML {
	return template.HTML(`<span class="mention">` + template.HTMLEscapeString(label) + `</span>`)
}

func (b messageBody) editable() (richtext.Content, error) {
	return b.doc.EditorWith(b.labels, "@someone", func(id, label string) (string, template.HTML, error) {
		if card, ok := b.cards[id]; ok {
			return opengraph.ContentType, card.HTML(), nil
		}
		if number, ok := strings.CutPrefix(id, "emoji:"); ok {
			return "application/vnd.campfire.custom-emoji", emojiAttachment(number, label), nil
		}
		return "application/vnd.campfire.mention", mention(label), nil
	})
}

func (cards previews) displayAttachment(id, label string) (template.HTML, error) {
	if card, ok := cards[id]; ok {
		return card.HTML(), nil
	}
	if number, ok := strings.CutPrefix(id, "emoji:"); ok {
		return emojiImageTag(number, label), nil
	}
	return mention(label), nil
}

type messageBody struct {
	cards   previews
	doc     richtext.Document
	labels  map[string]string
	content Body
}

func messageBodies(ctx context.Context, db sqlite.DB, room int64, sources []string, archiveHost string) ([]messageBody, error) {
	cards := previews{}
	docs, labels, err := cards.resolve(ctx, db, room, sources, archiveHost)
	if err != nil {
		return nil, err
	}
	bodies := make([]messageBody, len(docs))
	contents := make([]*Body, len(docs))
	for i, doc := range docs {
		body, err := doc.DisplayWith(labels, "@someone", cards.displayAttachment)
		if err != nil {
			return nil, err
		}
		if len(cards) > 0 {
			if ids := doc.References(); len(ids) == 1 {
				if card, ok := cards[ids[0]]; ok && card.Matches(body.Text) {
					body.HTML = card.HTML()
				}
			}
		}
		bodies[i] = messageBody{cards, doc, labels, Body{Content: body}}
		contents[i] = &bodies[i].content
	}
	return bodies, expandShortcodes(ctx, db, contents)
}

// Resolve and authorize submitted references inside the message transaction.
func prepareBody(ctx context.Context, tx *sqlite.Tx, room int64, input string) (string, Body, error) {
	bodies, err := messageBodies(ctx, tx, room, []string{input}, "")
	if err != nil {
		return "", Body{}, err
	}
	body := bodies[0]
	for _, id := range body.doc.References() {
		if body.labels[id] == "" {
			return "", Body{}, ErrBody
		}
	}
	if strings.TrimSpace(body.content.Text) == "" {
		return "", Body{}, ErrBody
	}
	markup, _, err := body.doc.Stored(body.labels, "@someone", "@")
	return markup, body.content, err
}
