package chat

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/record/sqlite"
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

func (h history) avatars(ctx context.Context, photos importPhotos) error {
	for _, p := range h.plan.Members {
		photos.add("", p)
	}
	if len(photos) == 0 {
		return nil
	}
	prefix := h.plan.Source + "/user/"
	pending, err := accounts.PendingAvatars(ctx, sqlite.Wrap(h.db), prefix, slices.Collect(maps.Keys(photos)))
	if err != nil {
		return err
	}
	for _, p := range pending {
		if err := h.attachPhoto(ctx, p, photos[p.SourceID]); err != nil {
			return err
		}
	}
	return nil
}

func (h history) thumbnail(ctx context.Context, photo importPhoto) ([]byte, error) {
	file, err := h.download(ctx, photo.channel, imports.File{Name: "avatar", URL: photo.url}, accounts.AvatarLimit)
	if err != nil || file == nil {
		return nil, err
	}
	data, err := io.ReadAll(file)
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	return accounts.PrepareAvatar(ctx, data)
}

func (h history) attachPhoto(ctx context.Context, p accounts.PendingAvatar, photo importPhoto) error {
	image, err := h.thumbnail(ctx, photo)
	if err != nil {
		return err
	}
	return h.change(ctx, func(tx *sqlite.Tx) error {
		return p.Attach(ctx, tx, image)
	})
}
