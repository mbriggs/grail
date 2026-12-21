package chat

import (
	"context"
	"database/sql"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

const EmojiLimit = 128 << 10

var emojiName = regexp.MustCompile("^[a-z0-9_+-]{1,14}$")

type emojiError string

func (e emojiError) Error() string { return string(e) }

const (
	ErrEmojiName  emojiError = "Use up to 14 letters, numbers, +, - or _"
	ErrEmojiTaken emojiError = "That name is taken"
	ErrEmojiSize  emojiError = "Use an image smaller than 128 KB"
	ErrEmojiImage emojiError = "Use a PNG, GIF, JPEG or WebP image"
)

type Emoji struct {
	Name      string
	ID        int64
	Removable bool
}

func (e Emoji) Shortcode() string { return ":" + e.Name + ":" }

func Emojis(ctx context.Context, db record.DB, actor int64) ([]Emoji, error) {
	return listEmojis(ctx, db, actor)
}

// Keep GIF and WebP bytes intact. Resizing flattens animation.
func emojiImage(data []byte) ([]byte, string, error) {
	if len(data) > EmojiLimit {
		return nil, "", ErrEmojiSize
	}
	source, err := storage.DecodeImage(data)
	if err != nil {
		return nil, "", ErrEmojiImage
	}
	switch source.Format {
	case "gif", "webp":
		return data, "image/" + source.Format, nil
	case "png", "jpeg":
		if preview := source.Thumbnail(128, 128); preview != nil {
			return preview, "image/png", nil
		}
	}
	return nil, "", ErrEmojiImage
}

func AddEmoji(ctx context.Context, db *sql.DB, actor int64, name string, data []byte) error {
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), ":", "")
	if !emojiName.MatchString(name) {
		return ErrEmojiName
	}
	body, media, err := emojiImage(data)
	if err != nil {
		return err
	}
	// Validate the image outside the writer lock, then recheck permissions
	// and let only the unique name constraint identify a duplicate.
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		allowed, err := accounts.CanAddEmoji(ctx, tx, actor)
		if err != nil {
			return err
		}
		if !allowed {
			return accounts.ErrForbidden
		}
		n, err := insertEmoji(ctx, tx, actor, name, body, media)
		if err == nil && n == 0 {
			return ErrEmojiTaken
		}
		return err
	})
}

func RemoveEmoji(ctx context.Context, db *sql.DB, actor, id int64) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		allowed, err := canRemoveEmoji(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if !allowed {
			return accounts.ErrForbidden
		}
		_, err = CustomEmojis.Where(CustomEmojis.ID.Eq(id)).DeleteAll(ctx, tx)
		return err
	})
}
