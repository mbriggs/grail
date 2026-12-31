package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mbriggs/grail/internal/assert"
)

// Disk publishes immutable originals and variants in a private directory
// on a filesystem with hard links. The application owns Root and serializes
// attachment with removal. Only Disk and trusted application code may write here.
type Disk struct {
	Root *os.Root
	// Prefix is empty or a lowercase label ending in a dash, such as "photo-".
	Prefix string
}

var diskPrefix = regexp.MustCompile("^([a-z][a-z0-9_-]*-)?$")
var diskToken = regexp.MustCompile("^[A-Z2-7]{26,}$")
var diskName = regexp.MustCompile("^(original|[a-z0-9][a-z0-9_-]*[.][a-z0-9._-]+)$")

// Reads and staged writes probe one byte beyond the limit.
func validDiskFile(name string, limit int64) bool {
	return limit > 0 && limit < math.MaxInt64 && diskName.MatchString(name)
}

func (d Disk) valid() bool {
	return d.Root != nil && diskPrefix.MatchString(d.Prefix)
}

// Check validates the root and namespace without touching disk.
func (d Disk) Check() error {
	if !d.valid() {
		return fs.ErrInvalid
	}
	return nil
}

// Reserve creates a fresh private directory. Never recreate a removed key.
func (d Disk) Reserve() (string, error) {
	if err := d.Check(); err != nil {
		return "", err
	}
	key := d.Prefix + rand.Text()
	owned := d.Owns(key)
	assert.That(owned, "storage: generated key outside disk namespace")
	if err := d.Root.Mkdir(key, 0700); err != nil {
		return "", err
	}
	if err := d.sync("."); err != nil {
		return "", err
	}
	return key, nil
}

// sync makes new names in a directory survive a power cut, as far as the filesystem
// allows. Syncing a file does not cover its name.
func (d Disk) sync(dir string) (err error) {
	f, err := d.Root.Open(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	err = f.Sync()
	if errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL) || runtime.GOOS == "windows" {
		return nil // The filesystem has no such thing for a directory.
	}
	return err
}

var _ Store = Disk{}

// Owns reports whether the key could have been issued by this disk.
// Check the live attachment separately before serving a request.
func (d Disk) Owns(key string) bool {
	return owns(d.Prefix, key)
}

func owns(prefix, key string) bool {
	tail, ok := strings.CutPrefix(key, prefix)
	return ok && diskPrefix.MatchString(prefix) && diskToken.MatchString(tail)
}

func (d Disk) check(ctx context.Context, key string) error {
	if d.Root == nil || !d.Owns(key) {
		return fs.ErrInvalid
	}
	return ctx.Err()
}

// Put publishes validated bytes under a key issued by Reserve.
func (d Disk) Put(ctx context.Context, key string, data []byte) (bool, error) {
	if err := d.check(ctx, key); err != nil {
		return false, err
	}
	if len(data) == 0 {
		return false, ErrInvalidUpload
	}
	return d.Publish(key, "original", bytes.NewReader(data), int64(len(data)), nil)
}

// Open opens the immutable original. The caller closes the reader.
func (d Disk) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	if err := d.check(ctx, key); err != nil {
		return nil, err
	}
	f, err := d.Root.Open(key + "/original")
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Stat reads the size of the published original.
func (d Disk) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	if err := d.check(ctx, key); err != nil {
		return ObjectInfo{}, err
	}
	info, err := d.Root.Stat(key + "/original")
	if err != nil {
		return ObjectInfo{}, err
	}
	if !info.Mode().IsRegular() {
		return ObjectInfo{}, fs.ErrInvalid
	}
	return ObjectInfo{Size: info.Size()}, nil
}

// Remove deletes a reservation, original and all its variants. Hold the
// same lock used by attach from the reference check through this call.
func (d Disk) Remove(ctx context.Context, key string) error {
	if err := d.check(ctx, key); err != nil {
		return err
	}
	return d.Root.RemoveAll(key)
}

// Publish stages a nonempty file up to limit bytes, then calls an optional
// check with a bounded reader and the byte count before publication.
// Use "original" or a lowercase variant filename with an extension,
// such as "preview-v2.png". Use Open for an authorized original and
// Variant for a generated file.
//
// Returns true for a new file and false with no error if another writer
// already published that name. The latter does not compare the two files.
// Bind retries to the same checksum and key before treating them as success.
func (d Disk) Publish(key, name string, src io.Reader, limit int64, check func(io.Reader, int64) error) (created bool, err error) {
	if d.Root == nil || !d.Owns(key) || src == nil || !validDiskFile(name, limit) {
		return false, fs.ErrInvalid
	}
	tmp := key + "/" + rand.Text()
	f, err := d.Root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return false, err
	}
	defer func() {
		if cleanupErr := d.Root.Remove(tmp); cleanupErr != nil && !errors.Is(cleanupErr, fs.ErrNotExist) {
			err = errors.Join(err, cleanupErr)
		}
	}()
	if stageFileErr := stageFile(f, src, limit, check); stageFileErr != nil {
		return false, stageFileErr
	}
	err = d.Root.Link(tmp, key+"/"+name)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return false, err
	}
	created = err == nil
	// Another writer may not have reached this point yet, so sync its name too.
	if err := d.sync(key); err != nil {
		return false, err
	}
	return created, nil
}

func stageFile(f *os.File, src io.Reader, limit int64, check func(io.Reader, int64) error) (err error) {
	defer func() { err = errors.Join(err, f.Close()) }()
	n, err := io.Copy(f, io.LimitReader(src, limit+1))
	if err != nil {
		return err
	}
	if n == 0 || n > limit {
		return ErrInvalidUpload
	}
	if check != nil {
		if err := check(io.NewSectionReader(f, 0, n), n); err != nil {
			return err
		}
	}
	return f.Sync()
}

// Sweep visits reservations older than before. Inside visit, exclude
// concurrent attaches, check all references and call Remove(ctx, key)
// for unreferenced keys before releasing that exclusion. Sweep itself
// removes only old staging files and named obsolete variants. Choose
// a cutoff older than any outstanding upload or attachment grant.
func (d Disk) Sweep(before time.Time, visit func(key string) error, retired ...string) error {
	if !d.valid() || visit == nil {
		return fs.ErrInvalid
	}
	if err := validateRetired(retired); err != nil {
		return err
	}
	entries, err := fs.ReadDir(d.Root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		key := entry.Name()
		if !entry.IsDir() || !d.Owns(key) {
			continue
		}
		old, err := olderThan(entry, before)
		if err != nil {
			return err
		}
		if old {
			if err := visit(key); err != nil {
				return err
			}
		}
		if err := d.clean(key, before, retired); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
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

func (d Disk) clean(key string, before time.Time, retired []string) error {
	files, err := fs.ReadDir(d.Root.FS(), key)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !file.Type().IsRegular() || (!diskToken.MatchString(file.Name()) && !slices.Contains(retired, file.Name())) {
			continue
		}
		old, err := olderThan(file, before)
		if err != nil {
			return err
		}
		if old {
			if err := d.Root.Remove(key + "/" + file.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func validateRetired(retired []string) error {
	for _, name := range retired {
		if name == "original" || !diskName.MatchString(name) {
			return fs.ErrInvalid
		}
	}
	return nil
}
