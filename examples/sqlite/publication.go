package sqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
	"golang.org/x/sync/semaphore"
)

// Bound buffered images across slow transfers independently of decoders.
var publications = semaphore.NewWeighted(4)

// Upload binds retries to one immutable key and digest.
type Upload struct {
	shop   Originals
	key    string
	digest [32]byte
}

// Reserve allocates a fresh key before the first upload attempt.
func (o Originals) Reserve(ctx context.Context, digest [32]byte) (Upload, error) {
	if o.Transport == nil {
		return Upload{}, errInvalidPhoto
	}
	f := inventory.OriginalUploads
	row, err := f.Create(ctx, o.DB, f.BlobKey.Set("photo-"+rand.Text()))
	if err != nil {
		return Upload{}, err
	}
	return Upload{o, row.BlobKey, digest}, nil
}

// Published holds proof of upload for one attachment transaction.
type Published struct{ key string }

// Publish reads an already bounded source. Retry with the same Upload
// after an uncertain PUT. Use a deadline for each attempt.
func (u Upload) Publish(ctx context.Context, src io.Reader) (Published, error) {
	if u.key == "" {
		return Published{}, errInvalidPhoto
	}
	if err := publications.Acquire(ctx, 1); err != nil {
		return Published{}, err
	}
	defer publications.Release(1)
	data, err := readPhoto(ctx, src, u.digest)
	if err != nil {
		return Published{}, err
	}
	m := photoMirror{u.shop.Transport, strings.TrimRight(u.shop.Bucket, "/")}
	if changeErr := m.change(ctx, http.MethodPut, u.key, data); changeErr != nil {
		return Published{}, changeErr
	}
	// Conditional PUT can report that a previous attempt won. Verify the
	// stored checksum in either case. An ETag alone cannot prove integrity.
	head, err := u.shop.metadata(ctx, m.bucket+"/"+mirrorPrefix+u.key, true)
	if err != nil {
		return Published{}, err
	}
	if head.ContentLength != int64(len(data)) || head.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(u.digest[:]) || head.Header.Get("Content-Encoding") != "" {
		return Published{}, errInvalidPhoto
	}
	return Published{u.key}, nil
}

func readPhoto(ctx context.Context, src io.Reader, digest [32]byte) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(src, photoLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > photoLimit || sha256.Sum256(data) != digest {
		return nil, errInvalidPhoto
	}
	if err := photoDecoders.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer photoDecoders.Release(1)
	if _, err := storage.DecodeImage(data); err != nil {
		return nil, errInvalidPhoto
	}
	return data, nil
}

// Attach consumes the reservation in the product edit transaction.
// Roll back the transaction on error. A rollback permits retry.
func (p Published) Attach(ctx context.Context, tx *sqlite.Tx, productID int64, filename, caption string) (inventory.ProductPhoto, error) {
	if _, err := inventory.OriginalUploads.Destroy(ctx, tx, p.key); err != nil {
		return inventory.ProductPhoto{}, err
	}
	return attachPhoto(ctx, tx, productID, Photo{p.key, filename, caption})
}

// Sweep expires abandoned reservations and removes unreferenced keys.
// Run periodically with a deadline. A late PUT may need another pass.
func (o Originals) Sweep(ctx context.Context, before time.Time) error {
	if o.Transport == nil {
		return errInvalidPhoto
	}
	f := inventory.OriginalUploads
	if _, err := f.Where(f.ReservedAt.Lt(before.Unix())).DeleteAll(ctx, o.DB); err != nil {
		return err
	}
	m := photoMirror{o.Transport, strings.TrimRight(o.Bucket, "/")}
	keys, err := m.keys(ctx)
	if err != nil {
		return err
	}
	for key := range keys {
		// One snapshot sees either the reservation or its committed attachment.
		// Once both are gone, the random key can never be attached again.
		var keep bool
		//grail:ignore query-in-loop Check the current reservation just before deleting each remote object.
		if err := o.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM original_uploads WHERE blob_key=?1)
 OR EXISTS(SELECT 1 FROM product_photos WHERE blob_key=?1)
 OR EXISTS(SELECT 1 FROM gallery_photos WHERE blob_key=?1)`, key).Scan(&keep); err != nil {
			return err
		}
		if !keep {
			if err := m.change(ctx, http.MethodDelete, key, nil); err != nil {
				return err
			}
		}
	}
	return nil
}
