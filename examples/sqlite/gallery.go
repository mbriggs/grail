package sqlite

import (
	"context"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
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
		return "", sqlite.ErrStale
	}
	token, err := g.References.SignURL(photo.AccessToken, time.Time{})
	if err != nil {
		return "", err
	}
	return richtext.GalleryFigure(token, caption)
}

// Resolve verified references in a single snapshot.
func (g Gallery) resolve(ctx context.Context, db sqlite.DB, tokens []string) ([]inventory.ProductPhoto, error) {
	if len(tokens) == 0 {
		return nil, nil
	}
	keys := make([]string, len(tokens))
	for i, item := range tokens {
		token, err := g.References.Verify(item)
		if err != nil {
			return nil, errGallery
		}
		keys[i] = token
	}
	byKey := make(map[string]inventory.ProductPhoto, len(keys))
	const query = `WITH wanted AS (SELECT value FROM json_each(?1))
 SELECT access_token,product_id,filename FROM product_photos WHERE access_token IN wanted
 UNION ALL SELECT access_token,product_id,filename FROM gallery_photos WHERE access_token IN wanted`
	var photo inventory.ProductPhoto
	dest := []any{&photo.AccessToken, &photo.ProductID, &photo.Filename}
	err := sqlite.ForEach(ctx, db, query, []any{sqlite.JSON(keys)}, dest, func() error {
		byKey[photo.AccessToken] = photo
		return nil
	})
	if err != nil {
		return nil, err
	}
	ordered := make([]inventory.ProductPhoto, len(keys))
	for i, key := range keys {
		if row, ok := byKey[key]; ok && g.Visible != nil && g.Visible(row.ProductID) {
			ordered[i] = row
		}
	}
	return ordered, nil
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
		markup, markupErr := claimed.Stored()
		if markupErr != nil {
			return inventory.Product{}, markupErr
		}
		if len(markup) > galleryStorageLimit {
			return inventory.Product{}, errGallery
		}
		rows, resolveErr := g.resolve(ctx, tx, claimed.Tokens())
		if resolveErr != nil {
			return inventory.Product{}, resolveErr
		}
		keep := make([]string, 0, len(rows))
		for _, row := range rows {
			if row.AccessToken == "" {
				return inventory.Product{}, sqlite.ErrStale
			}
			keep = append(keep, row.AccessToken)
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

func (g Gallery) previews(ctx context.Context, source string) (richtext.Gallery, map[string]richtext.Preview, error) {
	doc, err := galleryLinks.ParseGallery(source)
	if err != nil {
		return richtext.Gallery{}, nil, err
	}
	tokens := doc.Tokens()
	rows, err := g.resolve(ctx, g.DB, tokens)
	if err != nil {
		return richtext.Gallery{}, nil, err
	}
	previews := make(map[string]richtext.Preview, len(rows))
	expires := time.Now().Add(5 * time.Minute)
	for i, row := range rows {
		if row.AccessToken == "" {
			continue
		}
		link, err := g.Links.SignURL(row.AccessToken, expires)
		if err != nil {
			return richtext.Gallery{}, nil, err
		}
		previews[tokens[i]] = richtext.Preview{URL: "/photos/" + link, Media: "image/png", Filename: row.Filename}
	}
	return doc, previews, nil
}
