package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

// GalleryBucket hands the browser a short-lived, create-only PUT.
// Presign must bind the exact URL, method, headers and content length.
// Return only a query-signed URL. The reader uses the same private bucket.
type GalleryBucket struct {
	Presign func(*http.Request, time.Duration) (string, error)
	Originals
}

func (e photoEditor) reserveRemote(w http.ResponseWriter, r *http.Request, edit photoEdit, upload storage.DirectUpload) {
	ctx := r.Context()
	u, err := e.bucket.Reserve(ctx, upload.Digest)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	req, options, err := e.bucket.objects().UploadRequest(ctx, u.key, upload)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	url, err := e.bucket.Presign(req, 5*time.Minute)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	edit.Key, edit.Remote = u.key, &upload
	token, err := e.edits.SignURL(edit, time.Now().Add(30*time.Minute))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if err := upload.Respond(w, token, url, options); err != nil {
		report.Send(ctx, err, report.Options{Source: "photo.reservation", Unhandled: true})
	}
}

func (e photoEditor) verifyRemote(w http.ResponseWriter, r *http.Request) {
	id, user := e.editor(w, r)
	if user == "" {
		return
	}
	token := r.PostForm.Get("token")
	edit, err := e.edits.Verify(token)
	if err != nil || edit.Remote == nil || edit.Product != id || edit.Editor != sha256.Sum256([]byte(user)) || !e.bucket.objects().Owns(edit.Key) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	data, err := e.bucket.preview(ctx, edit)
	if errors.Is(err, errInvalidPhoto) {
		w.WriteHeader(422)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	// Publish proof only for a live reservation and the same product revision.
	if _, verifyErr := e.edits.Verify(token); verifyErr != nil {
		http.NotFound(w, r)
		return
	}
	_, err = inventory.SaveUploadPreview(ctx, sqlite.Wrap(e.DB), edit.Key, id, edit.Version, data)
	if errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(409)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	w.WriteHeader(204)
}

// Verify the original independently of the browser's PUT result. No
// database connection or decoder slot is held during the download.
func (o Originals) preview(ctx context.Context, edit photoEdit) ([]byte, error) {
	if err := downloads.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer downloads.Release(1)
	data, err := o.objects().ReadUpload(ctx, edit.Key, *edit.Remote)
	if err != nil {
		return nil, photoStorageError(err)
	}
	if http.DetectContentType(data) != edit.Remote.Media {
		return nil, errInvalidPhoto
	}
	if err := photoDecoders.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer photoDecoders.Release(1)
	preview := storage.Thumbnail(data, 256, 256)
	if preview == nil {
		return nil, errInvalidPhoto
	}
	return preview, nil
}
