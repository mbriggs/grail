package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"errors"
	"io/fs"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

//go:embed gallery.js
var galleryScript []byte

// UploadForm adds direct uploads to Form. Mount Trix and activestorage.js
// separately. authorize checks destination access and returns an editor ID.
// Visible governs source photos, including this product's inline photos.
func (g Gallery) UploadForm(secret []byte, authorize func(*http.Request, int64) string) (http.Handler, error) {
	e, err := g.Photos.newEditor(secret, authorize, "catalog.gallery.attach")
	if err != nil {
		return nil, err
	}
	if g.Bucket != nil {
		// Reservations and product edits must share one comparable handle.
		if !reflect.ValueOf(g.DB).Comparable() || g.Bucket.DB != g.DB || g.Bucket.Transport == nil || g.Bucket.Presign == nil {
			return nil, errInvalidPhoto
		}
		e.bucket = g.Bucket
	}
	browser := http.NewServeMux()
	if e.bucket != nil {
		browser.HandleFunc("POST /products/{id}/gallery/verify", e.verifyRemote)
	}
	browser.HandleFunc("/products/{id}/gallery", func(w http.ResponseWriter, r *http.Request) {
		_, user := e.editor(w, r)
		if user == "" {
			return
		}
		request := g
		request.pending, request.editor = e.edits, user
		request.Form(w, r)
	})
	browser.HandleFunc("POST /products/{id}/gallery/{version}/uploads", e.reserveUpload)
	browser.HandleFunc("GET /products/{id}/gallery/preview/{token}", func(w http.ResponseWriter, r *http.Request) {
		id, user := e.editor(w, r)
		if user == "" {
			return
		}
		edit, err := e.edits.Verify(r.PathValue("token"))
		if err != nil || (edit.Remote != nil) != (g.Bucket != nil) || edit.Product != id || edit.Editor != sha256.Sum256([]byte(user)) || g.Visible == nil || !g.Visible(id) {
			http.NotFound(w, r)
			return
		}
		if err := galleryRevision(r.Context(), e.DB, id, edit.Version); err != nil {
			if errors.Is(err, record.ErrStale) {
				http.NotFound(w, r)
			} else {
				web.Failure(w, r, err)
			}
			return
		}
		if edit.Remote != nil {
			data, err := inventory.UploadPreview(r.Context(), e.DB, edit.Key)
			if err != nil {
				web.Failure(w, r, err)
				return
			}
			storage.ServePNG(w, r, bytes.NewReader(data))
			return
		}
		e.servePreview(w, r, edit.Key)
	})
	mux := http.NewServeMux()
	mux.Handle("/products/", web.FormProtection{MaxBytes: GalleryFormLimit}.Handler(browser))
	if e.bucket == nil {
		mux.HandleFunc("PUT /uploads/{token}", e.put)
	}
	mux.Handle("GET /photos/{token}", g.Photos)
	mux.HandleFunc("GET /assets/gallery.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		if _, writeErr := w.Write(galleryScript); writeErr != nil {
			report.Send(r.Context(), writeErr, report.Options{Source: "gallery.script", Unhandled: true})
		}
	})
	return mux, nil
}

// Replace temporary, editor-bound grants with permanent attachment
// references inside the same writer transaction as the version check.
func (g Gallery) claim(ctx context.Context, tx record.Tx, id, version int64, doc richtext.Gallery) (richtext.Gallery, error) {
	claimed := map[string]string{}
	for _, token := range doc.Tokens() {
		grant, ok := strings.CutPrefix(token, "upload:")
		if !ok {
			continue
		}
		if len(claimed) == 0 {
			if err := galleryRevision(ctx, tx, id, version); err != nil {
				return richtext.Gallery{}, err
			}
		}
		permanent, err := g.attachUpload(ctx, tx, id, version, grant)
		if err != nil {
			return richtext.Gallery{}, err
		}
		claimed[token] = permanent
	}
	return doc.ReplaceTokens(claimed)
}

func (g Gallery) attachUpload(ctx context.Context, tx record.Tx, id, version int64, grant string) (string, error) {
	if g.pending == nil || g.editor == "" {
		return "", errGallery
	}
	edit, err := g.pending.Verify(grant)
	if err != nil || edit.Product != id || edit.Version != version || edit.Editor != sha256.Sum256([]byte(g.editor)) || !g.disk().Owns(edit.Key) {
		return "", errGallery
	}
	if (edit.Remote != nil) != (g.Bucket != nil) {
		return "", errGallery
	}
	return g.createUpload(ctx, tx, id, edit)
}
func (g Gallery) createUpload(ctx context.Context, tx record.Tx, id int64, edit photoEdit) (string, error) {
	f := inventory.GalleryPhotos
	preview := f.Preview.Null()
	if edit.Remote != nil {
		upload, err := inventory.OriginalUploads.Destroy(ctx, tx, edit.Key)
		if errors.Is(err, sql.ErrNoRows) || err == nil && upload.Preview == nil {
			return "", errGallery
		}
		if err != nil {
			return "", err
		}
		preview = f.Preview.Set(*upload.Preview)
	} else if _, err := g.disk().Stat(ctx, edit.Key); errors.Is(err, fs.ErrNotExist) {
		return "", errGallery
	} else if err != nil {
		return "", err
	}
	key := "gallery-" + rand.Text()
	_, err := f.Create(ctx, tx, f.AccessToken.Set(key), f.ProductID.Set(id), f.BlobKey.Set(edit.Key), f.Filename.Set(edit.Filename), preview)
	if err != nil {
		return "", err
	}
	return g.References.SignURL(key, time.Time{})
}

func galleryRevision(ctx context.Context, db record.DB, id, version int64) error {
	p := inventory.Products
	current, err := p.Where(p.ID.Eq(id), p.LockVersion.Eq(version)).Exists(ctx, db)
	if err == nil && !current {
		return record.ErrStale
	}
	return err
}
