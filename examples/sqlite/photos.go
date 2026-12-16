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
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
	"golang.org/x/sync/semaphore"
)

// Photos owns a private local directory shared by all handles to one shop.
// Use Open for the shop. Attach and Sweep rely on immediate writer transactions.
type Photos struct {
	DB    *sql.DB
	Files *os.Root
	Links *signed.Verifier[string]
}

type Photo struct {
	key               string
	Filename, Caption string
}

var photoDir = regexp.MustCompile(`^photo-[A-Z2-7]{26,}$`)
var stagedPhoto = regexp.MustCompile(`^[A-Z2-7]{26,}$`)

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

func (p Photos) reserve() (Photo, error) {
	key := "photo-" + rand.Text()
	if err := p.Files.Mkdir(key, 0700); err != nil {
		return Photo{}, err
	}
	return Photo{key: key}, nil
}

type photoUpload struct {
	Key string
	storage.DirectUpload
}

// Retries share a signed digest and key. Each writer stages separately.
// Link cannot overwrite a completed upload or recreate a swept directory.
func (p Photos) publish(ctx context.Context, src io.Reader, grant photoUpload) error {
	tmp := grant.Key + "/" + rand.Text()
	f, err := p.Files.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer p.Files.Remove(tmp)
	n, copyErr := io.Copy(f, io.LimitReader(src, photoLimit+1))
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return err
	}
	if n == 0 || n > photoLimit || grant.Size != 0 && n != grant.Size {
		return errInvalidPhoto
	}
	if err := photoDecoders.Acquire(ctx, 1); err != nil {
		return err
	}
	defer photoDecoders.Release(1)
	data, err := p.Files.ReadFile(tmp)
	if err != nil {
		return err
	}
	if sha256.Sum256(data) != grant.Digest || grant.Media != "" && http.DetectContentType(data) != grant.Media {
		return errInvalidPhoto
	}
	if _, err := storage.DecodeImage(data); err != nil {
		return errInvalidPhoto
	}
	if err := p.Files.Link(tmp, grant.Key+"/original"); !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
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
	entries, err := fs.ReadDir(p.Files.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		key := entry.Name()
		if !entry.IsDir() || !photoDir.MatchString(key) {
			continue
		}
		if old, err := olderThan(entry, before); err != nil {
			return err
		} else if !old {
			continue
		}
		removed, err := sqlite.Transaction(ctx, p.DB, func(tx *sqlite.Tx) (bool, error) {
			var used bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM product_photos WHERE blob_key=?1)
 OR EXISTS(SELECT 1 FROM gallery_photos WHERE blob_key=?1)`, key).Scan(&used)
			if err != nil || used {
				return false, err
			}
			return true, p.Files.RemoveAll(key)
		})
		if err != nil {
			return err
		}
		if !removed {
			if err := p.sweepStaging(key, before); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func olderThan(entry fs.DirEntry, before time.Time) (bool, error) {
	info, err := entry.Info()
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.ModTime().Before(before), err
}

// A process can exit before unlinking its private name, even after
// publication. Staging names never become attachment keys. Sweep them
// outside the writer transaction and leave newer retries alone.
func (p Photos) sweepStaging(key string, before time.Time) error {
	files, err := fs.ReadDir(p.Files.FS(), key)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !file.Type().IsRegular() || (file.Name() != "256.png" && file.Name() != "256-v2.png" && !stagedPhoto.MatchString(file.Name())) {
			continue
		}
		old, err := olderThan(file, before)
		if err != nil {
			return err
		}
		if old {
			if err := p.Files.Remove(key + "/" + file.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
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
	var key string
	var preview []byte
	err = p.DB.QueryRowContext(r.Context(), `SELECT blob_key,NULL FROM product_photos WHERE access_token=?1
 UNION ALL SELECT blob_key,preview FROM gallery_photos WHERE access_token=?1`, token).Scan(&key, &preview)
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
	data := storage.Thumbnail(src, 256, 256)
	if data == nil {
		return nil, fs.ErrNotExist
	}
	tmp := key + "/" + rand.Text()
	defer p.Files.Remove(tmp)
	if err := p.Files.WriteFile(tmp, data, 0600); err != nil {
		return nil, err
	}
	if err := p.Files.Link(tmp, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return p.Files.ReadFile(dst)
		}
		return nil, err
	}
	return data, nil
}
