package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"math"

	"golang.org/x/sync/semaphore"
)

// Variant builds an immutable derivative of an original. Change Name when
// the transform changes. Limit bounds each file read and the published bytes.
// Workers optionally shares a process-wide budget with upload decoders.
type Variant struct {
	Workers   *semaphore.Weighted
	Transform func([]byte) ([]byte, error)
	Name      string
	Limit     int64
}

// Variant serves a cache hit without reserving a worker. Concurrent misses
// can build twice, but all readers see the first published result.
func (d Disk) Variant(ctx context.Context, key string, v Variant) ([]byte, error) {
	if err := d.check(ctx, key); err != nil {
		return nil, err
	}
	if v.Transform == nil || v.Name == "original" || !diskName.MatchString(v.Name) || v.Limit <= 0 || v.Limit == math.MaxInt64 {
		return nil, fs.ErrInvalid
	}
	read := func() ([]byte, error) { return d.readFile(key, v.Name, v.Limit) }
	if data, err := read(); !errors.Is(err, fs.ErrNotExist) {
		return data, err
	}
	if v.Workers != nil {
		if err := v.Workers.Acquire(ctx, 1); err != nil {
			return nil, err
		}
		defer v.Workers.Release(1)
		if data, err := read(); !errors.Is(err, fs.ErrNotExist) {
			return data, err
		}
	}
	src, err := d.readFile(key, "original", v.Limit)
	if err != nil {
		return nil, err
	}
	data, err := v.Transform(src)
	if err != nil {
		return nil, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	created, err := d.Publish(key, v.Name, bytes.NewReader(data), v.Limit, nil)
	if err != nil {
		return nil, err
	}
	if !created {
		return read()
	}
	return data, nil
}

func (d Disk) readFile(key, name string, limit int64) (data []byte, err error) {
	f, err := d.Root.Open(key + "/" + name)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data, err = io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, ErrInvalidUpload
	}
	return data, nil
}
