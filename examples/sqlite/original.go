package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
	"golang.org/x/sync/semaphore"
)

// OriginalLink grants access to one attachment, independently of its preview.
type OriginalLink struct{ AccessToken string }

// Originals serves GET /originals/{token} from a private bucket. Use a
// dedicated signing purpose and a trusted transport that signs requests.
// DB supplies live attachment metadata. No local files are consulted.
type Originals struct {
	DB        record.DB
	Links     *signed.Verifier[OriginalLink]
	Transport http.RoundTripper
	Bucket    string
}

// Bound memory separately from the image decoder budget. Someone on a slow line keeps a
// place in sending for a while, so staging and checks of uploads have places of their own.
var (
	staging   = semaphore.NewWeighted(4)
	sending   = semaphore.NewWeighted(32) // At 5 MiB each.
	verifying = semaphore.NewWeighted(4)
)

func (o Originals) attachment(r *http.Request) (inventory.OriginalPhotoRow, error) {
	link, err := o.Links.Verify(r.PathValue("token"))
	if err != nil || link.AccessToken == "" {
		return inventory.OriginalPhotoRow{}, sql.ErrNoRows
	}
	return inventory.OriginalPhoto(r.Context(), o.DB, link.AccessToken)
}

func (o Originals) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if err := o.download(w, r); err != nil {
		web.Failure(w, r, err)
	}
}

func (o Originals) download(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	photo, err := o.attachment(r)
	if err != nil {
		return err
	}
	if acquireErr := sending.Acquire(ctx, 1); acquireErr != nil {
		return acquireErr
	}
	defer sending.Release(1)
	return web.Send(ctx, w, func(out http.ResponseWriter) error {
		if acquireErr := staging.Acquire(ctx, 1); acquireErr != nil {
			return acquireErr
		}
		defer staging.Release(1)
		if downloadErr := o.objects().ServeDownload(out, r, photo.BlobKey, photo.Filename); downloadErr != nil {
			return photoStorageError(downloadErr)
		}
		// The download may outlive the link or a product edit.
		current, err := o.attachment(r)
		if err != nil {
			return err
		}
		if current.BlobKey != photo.BlobKey || current.ProductID != photo.ProductID {
			return sql.ErrNoRows
		}
		return nil
	})
}

func (o Originals) objects() storage.Bucket {
	return photoBucket(o.Transport, o.Bucket)
}

func photoBucket(transport http.RoundTripper, url string) storage.Bucket {
	return storage.Bucket{URL: url, Prefix: "inventory/", KeyPrefix: photoPrefix, Transport: transport, Limit: photoLimit}
}

func photoStorageError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return sql.ErrNoRows
	case errors.Is(err, storage.ErrInvalidUpload):
		return errInvalidPhoto
	default:
		return err
	}
}
