package chat

import (
	"context"
	"io"

	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage/webp"
)

type importPhoto struct{ channel, url string }
type importPhotos map[string]importPhoto

// Collect even on replay. A worker can stop after committing a post but
// before it downloads the author's picture.
func (photos importPhotos) add(channel string, p imports.Person) {
	if p.ID != "" && !p.Bot && p.Avatar != "" && photos[p.ID].url == "" {
		photos[p.ID] = importPhoto{channel, p.Avatar}
	}
}

func (photos importPhotos) collect(m imports.Message) {
	photos.add(m.Path, m.Author)
	for _, p := range m.Mentions {
		photos.add(m.Path, p)
	}
	for _, r := range m.Reactions {
		for _, p := range r.People {
			photos.add(m.Path, p)
		}
	}
}

const wantedPhoto = ` FROM import_origins o JOIN users u ON u.id=o.user_id
 WHERE u.password_digest='' AND u.role<>'bot'
 AND NOT EXISTS (SELECT 1 FROM avatars WHERE user_id=u.id)`

func (h history) avatars(ctx context.Context, photos importPhotos) error {
	for _, p := range h.plan.Members {
		photos.add("", p)
	}
	if len(photos) == 0 {
		return nil
	}
	prefix := h.plan.Source + "/user/"
	rows, err := h.db.QueryContext(ctx, "SELECT o.key, u.id"+wantedPhoto+" AND o.key GLOB ? ORDER BY o.key", prefix+"*")
	if err != nil {
		return err
	}
	defer rows.Close()
	type portrait struct {
		key string
		id  int64
	}
	var pending []portrait
	for rows.Next() {
		var p portrait
		if err := rows.Scan(&p.key, &p.id); err != nil {
			return err
		}
		if _, ok := photos[p.key[len(prefix):]]; ok {
			pending = append(pending, p)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pending {
		if err := h.attachPhoto(ctx, p.id, p.key, photos[p.key[len(prefix):]]); err != nil {
			return err
		}
	}
	return nil
}

func (h history) thumbnail(ctx context.Context, photo importPhoto) ([]byte, error) {
	// Use the same input and output bounds as profile uploads.
	file, err := h.download(ctx, photo.channel, imports.File{Name: "avatar", URL: photo.url}, 1<<20)
	if err != nil || file == nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	return webp.Thumbnail(ctx, data, 512, 512)
}

func (h history) attachPhoto(ctx context.Context, id int64, key string, photo importPhoto) error {
	image, err := h.thumbnail(ctx, photo)
	if err != nil {
		return err
	}
	// A profile edit, account claim or change of origin during the
	// download wins. Never overwrite a user's own avatar.
	return h.change(ctx, func(tx *sqlite.Tx) error {
		if image == nil {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO avatars(user_id,data,version)
 SELECT u.id,?,random()`+wantedPhoto+" AND o.key=? AND u.id=?", image, key, id)
		return err
	})
}
