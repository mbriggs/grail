package cache

import (
	"context"
	"errors"
	"reflect"
	"time"
)

type valueStore interface {
	Stats(context.Context) (Stats, error)
	insertEntry(context.Context, string, []byte, time.Time) (bool, error)
	refreshStore
	read(context.Context, []string, map[string]string) (map[string][]byte, error)
	Set(context.Context, string, []byte, time.Duration) error
	SetIfAbsent(context.Context, string, []byte, time.Duration) (bool, error)
	SetMulti(context.Context, map[string][]byte, time.Duration) error
	SetVersions(context.Context, map[string]VersionedValue, time.Duration) error
	Delete(context.Context, string) (bool, error)
	DeleteMulti(context.Context, ...string) (int64, error)
	Clear(context.Context) (int64, error)
}

// Values is a typed view of a byte store. Configure a copy before sharing it.
// Size limits apply to serialized bytes before compression.
type Values[T any] struct {
	ring              *Keyring
	store             valueStore
	scoped            func(string) valueStore
	codec             Codec[T]
	formatID          uint8
	readers           map[uint8]Format[T]
	MaxBytes          int
	CompressThreshold int         // Zero disables compression on writes.
	Compressor        Compressor  // Defaults to Zlib.
	OnDecodeError     func(error) // Invalid entries are reported and treated as misses.
}

// Typed accepts a Postgres, SQLite, Sharded or Local store. Keep typed data in its own
// namespace. A nil codec selects JSON. The compression threshold defaults
// to 1 KiB and the uncompressed size limit defaults to 16 MiB.
func Typed[T any, S interface {
	valueStore
	WithVersion(string) S
}](store S, codec Codec[T]) Values[T] {
	if codec == nil {
		codec = JSON[T]{}
	}
	return Values[T]{
		store:             store,
		codec:             codec,
		scoped:            func(version string) valueStore { return store.WithVersion(version) },
		MaxBytes:          16 << 20,
		CompressThreshold: 1024,
	}
}

func (v Values[T]) WithVersion(version string) Values[T] {
	v.store = v.scoped(version)
	return v
}

func (v Values[T]) Get(ctx context.Context, key string) (value T, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	value, found, _, failure = v.lookup(ctx, key)
	return
}

// Keep a rejected frame for a conditional repair during Fetch.
func (v Values[T]) lookup(ctx context.Context, key string) (T, bool, []byte, error) {
	data, hit, err := v.store.Get(ctx, key)
	if err != nil || !hit {
		var zero T
		return zero, false, nil, err
	}
	value, ok, err := v.decodeEntry(key, data)
	return value, ok, data, err
}

func (v Values[T]) Exists(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Exists, 1)
	defer op.read(&found, &failure)
	_, hit, err := v.Get(ctx, key)
	return hit, err
}

func (v Values[T]) GetMulti(ctx context.Context, keys ...string) (map[string]T, error) {
	return v.read(ctx, keys, nil)
}

func (v Values[T]) GetVersions(ctx context.Context, versions map[string]string) (map[string]T, error) {
	return v.read(ctx, versionKeys(versions), versions)
}

func (v Values[T]) read(ctx context.Context, keys []string, versions map[string]string) (entries map[string]T, failure error) {
	ctx, op := begin(ctx, ReadMulti, len(keys))
	defer batchRead(op, &entries, &failure)
	entries, _, failure = v.lookupMany(ctx, keys, versions)
	return
}

func (v Values[T]) lookupMany(ctx context.Context, keys []string, versions map[string]string) (map[string]T, map[string][]byte, error) {
	rows, err := v.store.read(ctx, keys, versions)
	if err != nil {
		return nil, nil, err
	}
	result := make(map[string]T, len(rows))
	for key, data := range rows {
		view := v
		if versions != nil {
			view = v.WithVersion(versions[key])
		}
		value, ok, err := view.decodeEntry(key, data)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			result[key] = value
		}
	}
	return result, rows, nil
}

func (v Values[T]) Set(ctx context.Context, key string, value T, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.finish(&failure)
	data, err := v.encodeEntry(key, value)
	if err != nil {
		return err
	}
	return v.store.Set(ctx, key, data, ttl)
}

func (v Values[T]) SetIfAbsent(ctx context.Context, key string, value T, ttl time.Duration) (found bool, failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.changed(&found, &failure)
	data, err := v.encodeEntry(key, value)
	if err != nil {
		return false, err
	}
	return v.store.SetIfAbsent(ctx, key, data, ttl)
}

func (v Values[T]) SetMulti(ctx context.Context, values map[string]T, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	rows := make(map[string][]byte, len(values))
	for key, value := range values {
		data, err := v.encodeEntry(key, value)
		if err != nil {
			return err
		}
		rows[key] = data
	}
	return v.store.SetMulti(ctx, rows, ttl)
}

func (v Values[T]) SetVersions(ctx context.Context, values map[string]Versioned[T], ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	rows := make(map[string]VersionedValue, len(values))
	for key, item := range values {
		data, err := v.WithVersion(item.Version).encodeEntry(key, item.Value)
		if err != nil {
			return err
		}
		rows[key] = VersionedValue{Version: item.Version, Value: data}
	}
	return v.store.SetVersions(ctx, rows, ttl)
}

func (v Values[T]) Delete(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&found, &failure)
	return v.store.Delete(ctx, key)
}

func (v Values[T]) DeleteMulti(ctx context.Context, keys ...string) (affected int64, failure error) {
	ctx, op := begin(ctx, DeleteMulti, len(keys))
	defer op.removed(&affected, &failure)
	return v.store.DeleteMulti(ctx, keys...)
}

func (v Values[T]) Clear(ctx context.Context) (affected int64, failure error) {
	ctx, op := begin(ctx, Clear, 0)
	defer op.removed(&affected, &failure)
	return v.store.Clear(ctx)
}

func (v Values[T]) Fetch(ctx context.Context, key string, options FetchOptions, load func(context.Context) (T, error)) (T, error) {
	return v.FetchWith(ctx, key, options, fixed(load))
}

// FetchWith is like Fetch but lets the loader set the stored expiry and version.
func (v Values[T]) FetchWith(ctx context.Context, key string, options FetchOptions, load func(context.Context, *WriteOptions) (T, error)) (T, error) {
	var zero T
	if err := options.normalize(); err != nil {
		return zero, err
	}
	if load == nil {
		return zero, errors.New("cache: missing loader")
	}
	var data []byte
	if !options.Force {
		inner, op := fetchPhase(ctx, Read, Fetch, 1)
		value, hit, raw, err := v.lookup(inner, key)
		op.fetched(hit, err)
		if hit || err != nil {
			return value, err
		}
		data = raw
	}
	return v.refresh(ctx, Fetch, key, options, data, load)
}

func (v Values[T]) refresh(ctx context.Context, during EventKind, key string, options FetchOptions, invalid []byte, load loader[T]) (T, error) {
	var result T
	accept := func(data []byte) (bool, error) {
		value, ok, err := v.decodeEntry(key, data)
		if ok {
			result = value
		}
		return ok, err
	}
	_, err := refreshChecked(ctx, during, v.store, key, options, func(ctx context.Context, write *WriteOptions) ([]byte, error) {
		value, err := load(ctx, write)
		if err != nil {
			return nil, err
		}
		result = value
		if options.SkipNil && isNil(value) {
			return nil, nil
		}
		if _, current := v.store.binding(); write.revision.present && write.revision != current {
			return v.WithVersion(write.revision.value).encodeEntry(key, value)
		}
		return v.encodeEntry(key, value)
	}, invalid, accept)
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

func isNil(value any) bool {
	r := reflect.ValueOf(value)
	switch r.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice, reflect.Interface:
		return r.IsNil()
	}
	return false
}

func (v Values[T]) FetchMulti(ctx context.Context, keys []string, options FetchOptions, load func(context.Context, string) (T, error)) (map[string]T, error) {
	return v.fetchMany(ctx, keys, nil, options, load)
}

func (v Values[T]) FetchVersions(ctx context.Context, versions map[string]string, options FetchOptions, load func(context.Context, string) (T, error)) (map[string]T, error) {
	return v.fetchMany(ctx, versionKeys(versions), versions, options, load)
}

func (v Values[T]) fetchMany(ctx context.Context, keys []string, versions map[string]string, options FetchOptions, load func(context.Context, string) (T, error)) (map[string]T, error) {
	if err := options.normalize(); err != nil {
		return nil, err
	}
	if load == nil {
		return nil, errors.New("cache: missing loader")
	}
	var hits map[string]T
	var rows map[string][]byte
	if options.Force {
		hits = make(map[string]T, len(keys))
	} else {
		var err error
		inner, op := fetchPhase(ctx, ReadMulti, FetchMulti, len(keys))
		hits, rows, err = v.lookupMany(inner, keys, versions)
		batchRead(op, &hits, &err)
		if err != nil {
			return nil, err
		}
	}

	for _, key := range keys {
		if _, ok := hits[key]; ok {
			continue
		}
		view := v
		if versions != nil {
			view = v.WithVersion(versions[key])
		}
		data := rows[key]
		value, err := view.refresh(ctx, FetchMulti, key, options, data, func(ctx context.Context, _ *WriteOptions) (T, error) { return load(ctx, key) })
		if err != nil {
			return nil, err
		}
		hits[key] = value
	}
	return hits, nil
}
