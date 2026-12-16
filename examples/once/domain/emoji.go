package domain

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
)

const EmojiLimit = 128 << 10

var (
	emojiName     = regexp.MustCompile("^[a-z0-9_+-]{1,14}$")
	ErrEmojiName  = errors.New("Use up to 14 letters, numbers, +, - or _")
	ErrEmojiTaken = errors.New("That name is taken")
	ErrEmojiSize  = errors.New("Use an image smaller than 128 KB")
	ErrEmojiImage = errors.New("Use a PNG, GIF, JPEG or WebP image")
)

type Emoji struct {
	ID        int64
	Name      string
	Removable bool
}

func (e Emoji) Shortcode() string { return ":" + e.Name + ":" }

func CanAddEmoji(ctx context.Context, db sqlite.DB, actor int64) (bool, error) {
	account, err := Accounts.Find(ctx, db, 1)
	if err != nil {
		return false, err
	}
	actors := activePeople().Where(Users.ID.Eq(actor))
	if account.RestrictCustomEmojiToAdministrators {
		actors = actors.Where(Users.Role.Eq("administrator"))
	}
	return actors.Exists(ctx, db)
}

func Emojis(ctx context.Context, db *sql.DB, actor int64) ([]Emoji, error) {
	rows, err := db.QueryContext(ctx, `SELECT e.id,e.name,u.role='administrator' OR e.creator_id IS u.id
 FROM custom_emojis e JOIN users u ON u.id=? AND u.status='active' ORDER BY e.name`, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Emoji
	for rows.Next() {
		var e Emoji
		if err := rows.Scan(&e.ID, &e.Name, &e.Removable); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

// Keep GIF and WebP bytes intact. Resizing flattens animation.
func emojiImage(data []byte) ([]byte, string, error) {
	if len(data) > EmojiLimit {
		return nil, "", ErrEmojiSize
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err == nil {
		switch format {
		case "gif", "webp":
			if _, err := storage.DecodeImage(data); err == nil {
				return data, "image/" + format, nil
			}
		case "png", "jpeg":
			if preview := storage.Thumbnail(data, 128, 128); preview != nil {
				return preview, "image/png", nil
			}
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
		allowed, err := CanAddEmoji(ctx, tx, actor)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrForbidden
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO custom_emojis(creator_id,name,image,content_type)
 VALUES(?,?,?,?) ON CONFLICT(name) DO NOTHING`, actor, name, body, media)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			return ErrEmojiTaken
		}
		return err
	})
}

func RemoveEmoji(ctx context.Context, db *sql.DB, actor, id int64) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		var allowed bool
		err := tx.QueryRowContext(ctx, `SELECT u.role='administrator' OR e.creator_id IS u.id
 FROM custom_emojis e JOIN users u ON u.id=? AND u.status='active' WHERE e.id=?`, actor, id).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrForbidden
		}
		_, err = CustomEmojis.Where(CustomEmojis.ID.Eq(id)).DeleteAll(ctx, tx)
		return err
	})
}
