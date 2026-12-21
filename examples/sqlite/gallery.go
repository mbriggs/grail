package sqlite

import (
	"context"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
)

// Gallery quotes product photos by attachment version. Use a dedicated
// signing purpose and a request-local source product visibility check.
// Authorize the destination product separately before reading or saving.
type Gallery struct {
	Photos
	References *signed.Verifier[string]
	Bucket     *GalleryBucket
	Visible    func(productID int64) bool
	pending    *signed.Verifier[photoEdit]
	editor     string
}

const galleryStorageLimit = 128 << 10
const galleryEditorLimit = richtext.GalleryEditorLimit

var errGallery = richtext.ErrGallery
var galleryLinks = richtext.LinkPolicy{LocalPaths: true}

// Figure prepares a Trix figure for insertion in the editor.
func (g Gallery) Figure(photo inventory.ProductPhoto, caption string) (string, error) {
	if g.Visible == nil || !g.Visible(photo.ProductID) || photo.AccessToken == "" {
		return "", record.ErrStale
	}
	token, err := g.References.SignURL(photo.AccessToken, time.Time{})
	if err != nil {
		return "", err
	}
	return richtext.GalleryFigure(token, caption)
}

// Load the visible sources in a single snapshot.
func (g Gallery) sources(ctx context.Context, db record.DB, keys []string) (map[string]inventory.GallerySourcesRow, error) {
	if len(keys) == 0 || g.Visible == nil {
		return nil, nil //nolint:nilnil // No source rows to load.
	}
	byKey := make(map[string]inventory.GallerySourcesRow, len(keys))
	err := inventory.GallerySources(ctx, db, keys, func(photo inventory.GallerySourcesRow) error {
		if _, duplicate := byKey[photo.AccessToken]; duplicate {
			return errGallery
		}
		byKey[photo.AccessToken] = photo
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if row, ok := byKey[key]; ok && !g.Visible(row.ProductID) {
			delete(byKey, key)
		}
	}
	return byKey, nil
}

// Edit rebuilds the editor value with only currently visible figures.
func (g Gallery) Edit(ctx context.Context, source string) (string, error) {
	doc, previews, err := g.previews(ctx, source)
	if err != nil {
		return "", err
	}
	return doc.Editor(previews)
}

// Save rejects a stale source even if the destination revision still matches.
func (g Gallery) Save(ctx context.Context, id, version int64, source string) error {
	doc, err := galleryLinks.ParseGallery(source)
	if err != nil {
		return err
	}
	_, err = sqlite.Transaction(ctx, g.DB, func(tx *sqlite.Tx) (inventory.Product, error) {
		claimed, claimErr := g.claim(ctx, tx, id, version, doc)
		if claimErr != nil {
			return inventory.Product{}, claimErr
		}
		verified, verifyErr := claimed.Verify(g.References.Verify)
		if verifyErr != nil {
			return inventory.Product{}, verifyErr
		}
		markup, markupErr := verified.Stored()
		if markupErr != nil {
			return inventory.Product{}, markupErr
		}
		if len(markup) > galleryStorageLimit {
			return inventory.Product{}, errGallery
		}
		keep := verified.References()
		rows, resolveErr := g.sources(ctx, tx, keep)
		if resolveErr != nil {
			return inventory.Product{}, resolveErr
		}
		if len(rows) != len(keep) {
			return inventory.Product{}, record.ErrStale
		}
		f := inventory.GalleryPhotos
		if _, deleteAllErr := f.Where(f.ProductID.Eq(id), f.AccessToken.NotIn(keep...)).DeleteAll(ctx, tx); deleteAllErr != nil {
			return inventory.Product{}, deleteAllErr
		}
		p := inventory.Products
		return p.Update(ctx, tx, id, version, p.Gallery.Set(markup))
	})
	return err
}

// Render omits revoked figures and their captions. Never serve stored
// editor markup directly. Only short-lived thumbnail links reach readers.
func (g Gallery) Render(ctx context.Context, source string) (richtext.Content, error) {
	doc, previews, err := g.previews(ctx, source)
	if err != nil {
		return richtext.Content{}, err
	}
	content, err := doc.Display(previews)
	if err != nil {
		return richtext.Content{}, err
	}
	content.HTML = galleryLinks.AutoLink(content.HTML)
	return content, nil
}

func (g Gallery) previews(ctx context.Context, source string) (richtext.VerifiedGallery, map[string]richtext.Preview, error) {
	draft, err := galleryLinks.ParseGallery(source)
	if err != nil {
		return richtext.VerifiedGallery{}, nil, err
	}
	doc, err := draft.Verify(g.References.Verify)
	if err != nil {
		return richtext.VerifiedGallery{}, nil, err
	}
	rows, err := g.sources(ctx, sqlite.Wrap(g.DB), doc.References())
	if err != nil {
		return richtext.VerifiedGallery{}, nil, err
	}
	previews := make(map[string]richtext.Preview, len(rows))
	expires := time.Now().Add(5 * time.Minute)
	for key, row := range rows {
		link, err := g.Links.SignURL(key, expires)
		if err != nil {
			return richtext.VerifiedGallery{}, nil, err
		}
		previews[key] = richtext.Preview{URL: "/photos/" + link, Media: "image/png", Filename: row.Filename}
	}
	return doc, previews, nil
}
