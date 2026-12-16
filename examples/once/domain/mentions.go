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

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/text/cases"
)

type Suggestion struct{ Name, Token string }

func mentionSigner(ctx context.Context, db sqlite.DB) (*signed.Verifier[string], error) {
	key, err := MentionKeys.Find(ctx, db, 1)
	if err != nil {
		return nil, err
	}
	return signed.New[string]("campfire/user", key.Secret)
}

func Suggestions(ctx context.Context, db *sql.DB, viewer, room int64, query string) ([]Suggestion, error) {
	if _, _, err := RoomHeader(ctx, db, viewer, room); err != nil {
		return nil, err
	}
	signer, err := mentionSigner(ctx, db)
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
		token, err := signer.Sign(strconv.FormatInt(id, 10), time.Time{})
		if err != nil {
			return nil, err
		}
		list = append(list, Suggestion{name, token})
	}
	return list, rows.Err()
}

var ErrBody = errors.New("invalid message body")

// Scan a whole page together. Plain messages need no key or user lookup.
func resolve(ctx context.Context, db sqlite.DB, room int64, sources []string) ([]richtext.Document, map[string]string, error) {
	var signer *signed.Verifier[string]
	var keyErr error
	docs, err := richtext.ScanMany(sources, func(token string) (string, error) {
		if signer == nil && keyErr == nil {
			signer, keyErr = mentionSigner(ctx, db)
		}
		if keyErr != nil {
			return "", keyErr
		}
		return signer.Verify(token)
	})
	if keyErr != nil {
		return nil, nil, keyErr
	}
	if err != nil {
		return nil, nil, ErrBody
	}
	var ids []string
	for _, doc := range docs {
		ids = append(ids, doc.References()...)
	}
	if len(ids) == 0 {
		return docs, nil, nil
	}
	keys, err := json.Marshal(ids)
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.name FROM users u JOIN memberships m ON m.user_id=u.id
 WHERE m.room_id=? AND u.status='active' AND u.id IN (SELECT value FROM json_each(?))`, room, string(keys))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	labels := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		labels[id] = name
	}
	return docs, labels, rows.Err()
}

func mention(name string) template.HTML {
	return template.HTML(`<span class="mention">` + template.HTMLEscapeString(name) + `</span>`)
}

func editable(doc richtext.Document, labels map[string]string) (richtext.Content, error) {
	return doc.EditorWith(labels, "@someone", func(_, name string) (string, template.HTML, error) {
		return "application/vnd.campfire.mention", mention(name), nil
	})
}

func display(doc richtext.Document, labels map[string]string) (richtext.Content, error) {
	return doc.DisplayWith(labels, "@someone", func(_, name string) (template.HTML, error) {
		return mention(name), nil
	})
}

// Resolve and authorize submitted references inside the message transaction.
func prepareBody(ctx context.Context, tx *sqlite.Tx, room int64, input string) (string, richtext.Content, error) {
	docs, labels, err := resolve(ctx, tx, room, []string{input})
	if err != nil {
		return "", richtext.Content{}, err
	}
	doc := docs[0]
	for _, id := range doc.References() {
		if labels[id] == "" {
			return "", richtext.Content{}, ErrBody
		}
	}
	body, err := display(doc, labels)
	if err != nil || strings.TrimSpace(body.Text) == "" {
		return "", richtext.Content{}, ErrBody
	}
	markup, _, err := doc.Stored(labels, "@someone", "@")
	return markup, body, err
}
