package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	record "github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
	"golang.org/x/sync/semaphore"
)

// Photos owns a private local directory shared by all handles to one shop.
// Use Open for the shop. Attach and Sweep rely on immediate writer transactions.
type Photos struct {
	DB     *sql.DB
	Files  *os.Root
	Links  *signed.Verifier[string]
	decode func([]byte) (*storage.Image, error)
}

func (p Photos) decodeImage(data []byte) (*storage.Image, error) {
	if p.decode != nil {
		return p.decode(data)
	}
	return storage.DecodeImage(data)
}

type Photo struct {
	key               string
	Filename, Caption string
}

var photoDir = regexp.MustCompile(`^photo-[A-Z2-7]{26,}$`)

// Upload publishes immutable bytes only after checking the caller's digest.
// Interrupted writes and unclaimed uploads are eligible for Sweep.
func (p Photos) Upload(ctx context.Context, src io.Reader, digest [32]byte) (Photo, error) {
	photo, err := p.reserve()
	if err != nil {
		return Photo{}, err
	}
	if err := p.publish(ctx, src, photoUpload{photo.key, storage.DirectUpload{Digest: digest}}); err != nil {
		return Photo{}, err
	}
	return photo, nil
}

const photoLimit = 5 << 20

// All shop handles in this process share the decoder budget. Stream the
// incoming body to disk first so a slow client cannot hold a slot.
var photoDecoders = semaphore.NewWeighted(2)

// The original format ignored orientation. Version 2 truncated dimensions.
const photoThumbnail = "256-v3.png"

var errInvalidPhoto = errors.New("invalid photo")

func (p Photos) disk() storage.Disk { return storage.Disk{Root: p.Files, Prefix: "photo-"} }

func (p Photos) reserve() (Photo, error) {
	key, err := p.disk().Reserve()
	return Photo{key: key}, err
}

type photoUpload struct {
	Key string
	storage.DirectUpload
}

// Retries share a signed digest and key. Each writer stages separately.
// Link cannot overwrite a completed upload or recreate a swept directory.
func (p Photos) publish(ctx context.Context, src io.Reader, grant photoUpload) error {
	_, err := p.disk().Publish(grant.Key, "original", src, photoLimit, func(staged io.Reader, size int64) error {
		if grant.Size != 0 && grant.Size != size {
			return errInvalidPhoto
		}
		if err := photoDecoders.Acquire(ctx, 1); err != nil {
			return err
		}
		defer photoDecoders.Release(1)
		data := make([]byte, size)
		if _, err := io.ReadFull(staged, data); err != nil {
			return err
		}
		if sha256.Sum256(data) != grant.Digest || grant.Media != "" && http.DetectContentType(data) != grant.Media {
			return errInvalidPhoto
		}
		if _, err := p.decodeImage(data); err != nil {
			return errInvalidPhoto
		}
		return nil
	})
	if errors.Is(err, storage.ErrInvalidUpload) {
		return errInvalidPhoto
	}
	return err
}

// Attach replaces the product's link, even when reusing the original.
// Call inside the same transaction as the product edit.
func (p Photos) Attach(ctx context.Context, tx *sqlite.Tx, productID int64, photo Photo) (inventory.ProductPhoto, error) {
	if !photoDir.MatchString(photo.key) {
		return inventory.ProductPhoto{}, errors.New("missing photo")
	}
	if _, err := p.Files.Stat(photo.key + "/original"); err != nil {
		return inventory.ProductPhoto{}, err
	}
	return attachPhoto(ctx, tx, productID, photo)
}

func attachPhoto(ctx context.Context, tx *sqlite.Tx, productID int64, photo Photo) (inventory.ProductPhoto, error) {
	if photo.Filename == "" {
		photo.Filename = "photo"
	}
	f := inventory.ProductPhotos
	rows, err := f.UpsertAll(ctx, tx, []record.Row[inventory.ProductPhoto]{
		{f.ProductID.Set(productID), f.BlobKey.Set(photo.key), f.AccessToken.Set(rand.Text()), f.Filename.Set(photo.Filename), f.Caption.Set(photo.Caption)},
	}, record.UpsertOptions[inventory.ProductPhoto]{})
	if err != nil {
		return inventory.ProductPhoto{}, err
	}
	return rows[0], nil
}

// Sweep checks one directory at a time. Holding the SQLite writer lock from
// the last reference check through removal excludes a concurrent Attach.
func (p Photos) Sweep(ctx context.Context, before time.Time) error {
	return p.disk().Sweep(before, func(key string) error {
		return sqlite.TransactionFunc(ctx, p.DB, func(tx *sqlite.Tx) error {
			var used bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM product_photos WHERE blob_key=?1)
 OR EXISTS(SELECT 1 FROM gallery_photos WHERE blob_key=?1)`, key).Scan(&used)
			if err != nil || used {
				return err
			}
			return p.Files.RemoveAll(key)
		})
	}, "256.png", "256-v2.png")
}

// ServeHTTP mounts at GET /photos/{token}. Each request verifies the
// expiring link and checks that its particular attachment still exists.
func (p Photos) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	token, err := p.Links.Verify(r.PathValue("token"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	key, preview, err := inventory.PhotoPreview(r.Context(), p.DB, token)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if preview != nil {
		storage.ServePNG(w, r, bytes.NewReader(preview))
		return
	}
	p.servePreview(w, r, key)
}

func (p Photos) servePreview(w http.ResponseWriter, r *http.Request, key string) {
	if !photoDir.MatchString(key) {
		http.NotFound(w, r)
		return
	}
	data, err := p.thumbnail(r.Context(), key)
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	storage.ServePNG(w, r, bytes.NewReader(data))
}

// Competing readers may resize twice. A hard link publishes a complete PNG
// exactly once. A stale reader cannot recreate a purged directory.
func (p Photos) thumbnail(ctx context.Context, key string) ([]byte, error) {
	dst := key + "/" + photoThumbnail
	if data, err := p.Files.ReadFile(dst); !errors.Is(err, fs.ErrNotExist) {
		return data, err
	}
	if err := photoDecoders.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer photoDecoders.Release(1)
	// A competing reader may have published while we waited.
	if data, err := p.Files.ReadFile(dst); !errors.Is(err, fs.ErrNotExist) {
		return data, err
	}
	src, err := p.Files.ReadFile(key + "/original")
	if err != nil {
		return nil, err
	}
	img, err := p.decodeImage(src)
	if err != nil {
		return nil, fs.ErrNotExist
	}
	data := img.Thumbnail(256, 256)
	if data == nil {
		return nil, fs.ErrNotExist
	}
	created, err := p.disk().Publish(key, photoThumbnail, bytes.NewReader(data), int64(len(data)), nil)
	if err != nil {
		return nil, err
	}
	if !created {
		return p.Files.ReadFile(dst)
	}
	return data, nil
}
