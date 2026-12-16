package chat

import (
	"bytes"
	"context"
	"errors"
	"image"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/storage"
)

const MaxEmojiSize = 128 << 10

var (
	emojiName     = regexp.MustCompile("^[a-z0-9_+-]{1,14}$")
	ErrEmojiName  = errors.New("Use up to 14 letters, numbers, +, - or _")
	ErrEmojiTaken = errors.New("That name is taken")
	ErrEmojiImage = errors.New("Use a PNG, JPEG, GIF or WebP up to 128 KB")
)

// Emoji lists omit the image bytes. Each image is fetched separately by ID.
type Emoji struct {
	ID        int64
	Name      string
	CreatorID *int64 `db:"creator_id"`
}

func Emojis(ctx context.Context, db record.DB) ([]Emoji, error) {
	e := &CustomEmojis
	return record.Scan[Emoji](ctx, db, e.Query().Project(e.ID, e.Name, e.CreatorID).Order(e.Name.Asc()))
}

func SuggestEmoji(ctx context.Context, db record.DB, filter string) ([]Emoji, error) {
	if !validText(filter) || len(filter) > 14 {
		return nil, nil
	}
	e := &CustomEmojis
	q := e.Query().Project(e.ID, e.Name, e.CreatorID)
	if strings.TrimSpace(filter) != "" {
		pattern := arel.EscapeLike(strings.ToLower(filter)) + "%"
		prefix := arel.Case(e.Name.Like(pattern), 1).Else(0)
		q = q.Where(e.Name.Like("%" + pattern)).Order(prefix.Desc())
	}
	return record.Scan[Emoji](ctx, db, q.Order(e.Name.Asc()).Limit(20))
}

func (a Account) CanAddEmoji(u User) bool {
	return !a.RestrictCustomEmojiToAdministrators || u.Administrator()
}

func (e Emoji) ManagedBy(u User) bool {
	return u.Administrator() || e.CreatorID != nil && *e.CreatorID == u.ID
}

func emojiImage(data []byte) ([]byte, string, error) {
	if len(data) > MaxEmojiSize {
		return nil, "", ErrEmojiImage
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrEmojiImage
	}
	switch format {
	case "gif", "webp":
		if _, err := storage.DecodeImage(data); err == nil {
			return data, "image/" + format, nil
		}
	case "png", "jpeg":
		if png := storage.Thumbnail(data, 128, 128); len(png) > 0 && len(png) <= MaxEmojiSize {
			return png, "image/png", nil
		}
	}
	return nil, "", ErrEmojiImage
}

func (u User) AddEmoji(ctx context.Context, db record.DB, name string, data []byte) error {
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), ":", "")
	if !emojiName.MatchString(name) {
		return ErrEmojiName
	}
	data, kind, err := emojiImage(data)
	if err != nil {
		return err
	}
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		actor, err := activeActor(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		account, err := Accounts.Where(Accounts.ID.Eq(1)).ForShare().First(ctx, tx)
		if err != nil {
			return err
		}
		if !account.CanAddEmoji(actor) {
			return ErrForbidden
		}
		e := &CustomEmojis
		_, err = e.Create(ctx, tx, e.CreatorID.Set(actor.ID), e.Name.Set(name), e.Image.Set(data), e.ContentType.Set(kind))
		if uniqueConflict(err, "custom_emojis", "custom_emojis_name_key") {
			return ErrEmojiTaken
		}
		return err
	})
}

func (u User) RemoveEmoji(ctx context.Context, db record.DB, id int64) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		actor, err := activeActor(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		e, err := CustomEmojis.Where(CustomEmojis.ID.Eq(id)).ForUpdate().First(ctx, tx)
		if err != nil {
			return err
		}
		if !(Emoji{CreatorID: e.CreatorID}).ManagedBy(actor) {
			return ErrForbidden
		}
		_, err = CustomEmojis.Destroy(ctx, tx, id)
		return err
	})
}

func EmojiIDs(ctx context.Context, db record.DB, names []string) (map[string]int64, error) {
	rows, err := db.Query(ctx, "SELECT name, id FROM custom_emojis WHERE name = ANY($1)", names)
	if err != nil {
		return nil, err
	}
	images := map[string]int64{}
	var name string
	var id int64
	_, err = pgx.ForEachRow(rows, []any{&name, &id}, func() error {
		images[name] = id
		return nil
	})
	return images, err
}
