package sqlite

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record/sqlite"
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
	f := inventory.ProductPhotos
	keys, err := sqlite.Pluck(ctx, p.DB, f.BlobKey.SelectFrom(f.Distinct()))
	if err != nil {
		return err
	}
	for _, key := range keys {
		if !m.Owns(key) {
			return errInvalidPhoto
		}
		if !remote[key] {
			if err := p.copyOriginal(ctx, m, key); err != nil {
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
func (p Photos) removeSwept(ctx context.Context, m storage.Store, key string) error {
	if _, err := p.Files.Stat(key); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return m.Remove(ctx, key)
}

func (p Photos) copyOriginal(ctx context.Context, m storage.Store, key string) error {
	f, err := p.disk().Open(ctx, key)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, photoLimit+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if _, putErr := m.Put(ctx, key, data); putErr != nil {
		return putErr
	}
	// Sweep can complete while the PUT is in flight.
	return p.removeSwept(ctx, m, key)
}
