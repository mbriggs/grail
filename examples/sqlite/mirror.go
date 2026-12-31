package sqlite

import (
	"context"
	"errors"
	"io/fs"
	"net/http"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/storage"
)

// Mirror reconciles shared originals with a private S3-compatible bucket.
// Reserve the inventory/ prefix exclusively for this shop. Supply a signing
// transport and a deadline. Run periodically, including after Sweep.
// A late PUT after a lost reply may require another pass.
func (p Photos) Mirror(ctx context.Context, transport http.RoundTripper, bucket string) error {
	if transport == nil {
		return errors.New("missing photo mirror transport")
	}
	m := photoBucket(transport, bucket)
	remote, err := m.Keys(ctx)
	if err != nil {
		return err
	}
	f, g := inventory.ProductPhotos, inventory.GalleryPhotos
	keys, err := record.Pluck(ctx, p.DB, f.BlobKey.SelectFrom(f.Distinct()))
	if err != nil {
		return err
	}
	// A stored preview means that the original went straight to a bucket.
	gallery, err := record.Pluck(ctx, p.DB, g.BlobKey.SelectFrom(g.Where(g.Preview.IsNull()).Distinct()))
	if err != nil {
		return err
	}
	for _, key := range append(keys, gallery...) {
		if !m.Owns(key) {
			return errInvalidPhoto
		}
		if !remote[key] {
			if err := m.Copy(ctx, p.disk(), key); err != nil {
				return err
			}
			// Sweep can complete while the PUT is in flight.
			if err := p.removeSwept(ctx, m, key); err != nil {
				return err
			}
		}
		delete(remote, key)
	}
	for key := range remote {
		if err := p.removeSwept(ctx, m, key); err != nil {
			return err
		}
	}
	return nil
}

// An unattached original can be linked again until Sweep removes its
// directory. Once gone, neither Attach nor a late browser PUT can revive it.
// An original without a directory may also be one that only a bucket has.
func (p Photos) removeSwept(ctx context.Context, m storage.Store, key string) error {
	if _, err := p.Files.Stat(key); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if used, err := inventory.OriginalInUse(ctx, p.DB, key); err != nil || used {
		return err
	}
	return m.Remove(ctx, key)
}
