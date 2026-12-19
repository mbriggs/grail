package chat

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/storage"
)

// ImportHistory replays an inspected export as its administrator. Each
// source message commits independently so interrupted runs can be retried.
func ImportHistory(ctx context.Context, db *sql.DB, creator int64, plan imports.Plan, limit AttachmentLimit) error {
	return (history{db: db, creator: creator, plan: plan, limit: int64(limit)}).run(ctx)
}

type history struct {
	claim   *ImportRun
	db      *sql.DB
	creator int64
	plan    imports.Plan
	limit   int64
	fetch   func(context.Context, string, imports.File) (*storage.Upload, error)
}

func (h history) download(ctx context.Context, channel string, file imports.File, limit int64) (*storage.Upload, error) {
	if h.fetch != nil {
		return h.fetch(ctx, channel, file)
	}
	return h.plan.Download(ctx, channel, file, limit)
}

type importedFile struct {
	draft   Draft
	file    MessageFile
	missing string
}

// Skip known messages before downloads. Recheck under BEGIN IMMEDIATE:
// another worker can finish while this one is fetching attachments.
func (h history) write(ctx context.Context, room int64, m imports.Message) error {
	seen := ImportOrigins.Where(ImportOrigins.KeyColumn.Eq(m.Key))
	if exists, err := seen.Exists(ctx, h.db); err != nil || exists {
		return err
	}
	var files []importedFile
	for _, src := range m.Files {
		upload, err := h.download(ctx, m.Path, src, h.limit)
		if err != nil {
			return err
		}
		if upload != nil {
			defer upload.Close()
		}
		draft := Draft{File: upload, Limit: h.limit}
		info, err := draft.attachment()
		if err != nil && !errors.Is(err, ErrBody) {
			return err
		}
		files = append(files, importedFile{draft, info, src.Name})
	}
	return h.change(ctx, func(tx *sqlite.Tx) error {
		if exists, err := seen.Exists(ctx, tx); err != nil || exists {
			return err
		}
		author, err := h.person(ctx, tx, m.Author)
		if err != nil {
			return err
		}
		// A mention or a boost alone never gives access to Discord history.
		if h.plan.Source == "discord" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO memberships(room_id,user_id) VALUES(?,?) ON CONFLICT DO NOTHING`, room, author); err != nil {
				return err
			}
		}
		// A sticker alone still identifies a participant in the channel.
		if len(m.Parts) == 0 && len(files) == 0 {
			return nil
		}
		body, err := h.body(ctx, tx, room, m)
		if err != nil {
			return err
		}
		first, err := writeParts(ctx, tx, room, author, m.CreatedAt, body, files)
		if err != nil || first.ID == 0 {
			return err
		}
		if err := h.boost(ctx, tx, first, m.Reactions); err != nil {
			return err
		}
		_, err = ImportOrigins.Create(ctx, tx, ImportOrigins.KeyColumn.Set(m.Key), ImportOrigins.MessageID.Set(first.ID))
		return err
	})
}

func writeParts(ctx context.Context, tx *sqlite.Tx, room, author int64, at time.Time, body preparedBody, files []importedFile) (Message, error) {
	var first Message
	if body.markup != "" {
		var err error
		first, err = (Draft{}).persist(ctx, tx, room, author, rand.Text(), at.UnixMicro(), body, &MessageFile{})
		if err != nil {
			return Message{}, err
		}
	}
	for i, part := range files {
		var fallback preparedBody
		if part.file.Filename == "" {
			text := part.missing + " couldn't be copied over"
			fallback = preparedBody{markup: "<p>" + html.EscapeString(text) + "</p>", indexText: text}
		}
		created := at.Add(time.Duration(i+1) * time.Millisecond)
		msg, err := part.draft.persist(ctx, tx, room, author, rand.Text(), created.UnixMicro(), fallback, &part.file)
		if err != nil {
			return Message{}, err
		}
		if first.ID == 0 {
			first = msg
		}
	}
	return first, nil
}

func (h history) boost(ctx context.Context, tx *sqlite.Tx, first Message, reactions []imports.Reaction) error {
	type boost struct {
		user    int64
		content string
	}
	seen := map[boost]bool{}
	for _, r := range reactions {
		for _, p := range r.People {
			// Only message authors can fall back to the importing administrator.
			if p.ID == "" {
				return imports.ErrUnreadable
			}
			id, err := h.person(ctx, tx, p)
			if err != nil {
				return err
			}
			key := boost{id, r.Content}
			if seen[key] {
				continue
			}
			seen[key] = true
			_, err = Boosts.Create(ctx, tx, Boosts.MessageID.Set(first.ID), Boosts.BoosterID.Set(id), Boosts.Content.Set(r.Content), Boosts.CreatedAt.Set(first.CreatedAt))
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (h history) body(ctx context.Context, tx *sqlite.Tx, room int64, m imports.Message) (preparedBody, error) {
	keys, err := attachmentSigners(ctx, tx)
	if err != nil {
		return preparedBody{}, err
	}
	labels := map[string]string{}
	tokens := make(map[string]string)
	sign := func(p imports.Person) (string, error) {
		if token, ok := tokens[p.ID]; ok {
			return token, nil
		}
		if p.ID == "" {
			return "", imports.ErrUnreadable
		}
		id, err := h.person(ctx, tx, p)
		if err != nil {
			return "", err
		}
		ref := strconv.FormatInt(id, 10)
		// Keep the signed slot even when Discord hasn't granted membership
		// yet. Display always resolves visibility against current membership.
		labels[ref] = "@"
		token, err := keys.user.Sign(ref, time.Time{})
		tokens[p.ID] = token
		return token, err
	}
	// Discord can list people even when their names are missing from
	// the exported text. Import their identities without granting access.
	for _, p := range m.Mentions {
		if _, err := sign(p); err != nil {
			return preparedBody{}, err
		}
	}
	markup, err := h.plan.Markup(m, sign)
	if err != nil {
		return preparedBody{}, err
	}
	if m.ReplyTo != "" {
		quote, err := importQuote(ctx, tx, room, m.ReplyTo)
		if err != nil {
			return preparedBody{}, err
		}
		markup = quote + markup
	}
	doc, err := messageLinks.Scan(markup, keys.user.Verify)
	if err != nil {
		return preparedBody{}, err
	}
	stored, text, err := doc.Stored(labels, "@someone", "@")
	return preparedBody{markup: stored, indexText: text}, err
}

// An export can reference an arbitrary message ID. Never copy text
// from a different room into this room's history.
func importQuote(ctx context.Context, tx *sqlite.Tx, room int64, key string) (string, error) {
	var id int64
	var body, filename, name string
	err := tx.QueryRowContext(ctx, `SELECT m.id,m.body,coalesce(f.filename,''),u.name FROM import_origins o
 JOIN messages m ON m.id=o.message_id JOIN users u ON u.id=m.creator_id
 LEFT JOIN message_files f ON f.message_id=m.id
 WHERE o.key=? AND m.room_id=?`, key, room).Scan(&id, &body, &filename, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	resolved, err := resolveBody(ctx, tx, room, body)
	if err != nil {
		return "", err
	}
	plain, err := resolved.plain("")
	if err != nil {
		return "", err
	}
	text := richtext.Truncate(plainTextBody(plain, filename), 1000, "...")
	escaped := strings.ReplaceAll(html.EscapeString(text), "\n", "<br>")
	return fmt.Sprintf(`<blockquote><div>%s</div></blockquote><cite>%s <a href="%s">#</a></cite>`, escaped, html.EscapeString(name), paths.AtMessage(room, id)), nil
}
