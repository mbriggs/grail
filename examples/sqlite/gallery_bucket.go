package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

// GalleryBucket hands the browser a short-lived, create-only PUT.
// Presign must bind the exact URL, method, headers and content length.
// Return only a query-signed URL. The reader uses the same private bucket.
type GalleryBucket struct {
	Originals
	Presign func(*http.Request, time.Duration) (string, error)
}

func (e photoEditor) reserveRemote(w http.ResponseWriter, r *http.Request, edit photoEdit, upload storage.DirectUpload) {
	ctx := r.Context()
	u, err := e.bucket.Reserve(ctx, upload.Digest)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, e.bucket.objectURL(u.key), nil)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	req.ContentLength = upload.Size
	req.Header.Set("Content-Type", upload.Media)
	headers := map[string]string{"If-None-Match": "*", "X-Amz-Checksum-Sha256": base64.StdEncoding.EncodeToString(upload.Digest[:])}
	for k, v := range headers {
		req.Header.Set(k, v)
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
	if err := upload.Respond(w, token, url, storage.UploadOptions{Headers: headers, Verify: true}); err != nil {
		report.Send(ctx, err, report.Options{Source: "photo.reservation", Unhandled: true})
	}
}

func (o Originals) objectURL(key string) string {
	return strings.TrimRight(o.Bucket, "/") + "/" + mirrorPrefix + key
}

func (e photoEditor) verifyRemote(w http.ResponseWriter, r *http.Request) {
	id, user := e.editor(w, r)
	if user == "" {
		return
	}
	token := r.PostForm.Get("token")
	edit, err := e.edits.Verify(token)
	if err != nil || edit.Remote == nil || edit.Product != id || edit.Editor != sha256.Sum256([]byte(user)) || !photoDir.MatchString(edit.Key) {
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
	err = inventory.SaveUploadPreview(ctx, e.DB, edit.Key, id, edit.Version, data)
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
	url := o.objectURL(edit.Key)
	head, err := o.metadata(ctx, url, true)
	if err != nil {
		return nil, err
	}
	u := edit.Remote
	if head.ContentLength != u.Size || head.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(u.Digest[:]) || head.Header.Get("Content-Encoding") != "" {
		return nil, errInvalidPhoto
	}
	var buf bytes.Buffer
	if err := o.fetch(ctx, &buf, head.Header, 200, url, head.Header.Get("ETag")); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	if sha256.Sum256(data) != u.Digest || http.DetectContentType(data) != u.Media {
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
