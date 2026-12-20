package storage

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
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

func (d Disk) valid() bool {
	return d.Root != nil && diskPrefix.MatchString(d.Prefix)
}

// Reserve creates a fresh private directory. Never recreate a removed key.
func (d Disk) Reserve() (string, error) {
	if !d.valid() {
		return "", fs.ErrInvalid
	}
	key := d.Prefix + rand.Text()
	if err := d.Root.Mkdir(key, 0700); err != nil {
		return "", err
	}
	return key, nil
}

func (d Disk) owns(key string) bool {
	tail, ok := strings.CutPrefix(key, d.Prefix)
	return ok && diskToken.MatchString(tail)
}

// Publish stages a nonempty file up to limit bytes, then calls an optional
// check with a bounded reader and the byte count before publication.
// Use "original" or a lowercase variant filename with an extension, such as "preview-v2.png". Open a
// completed file with Root.Open(key+"/"+name) after authorization.
//
// Returns true for a new file and false with no error if another writer
// already published that name. The latter does not compare the two files.
// Bind retries to the same checksum and key before treating them as success.
func (d Disk) Publish(key, name string, src io.Reader, limit int64, check func(io.Reader, int64) error) (bool, error) {
	if !d.valid() || !d.owns(key) || !diskName.MatchString(name) || src == nil || limit <= 0 || limit == math.MaxInt64 {
		return false, fs.ErrInvalid
	}
	tmp := key + "/" + rand.Text()
	f, err := d.Root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return false, err
	}
	defer d.Root.Remove(tmp)
	if stageFileErr := stageFile(f, src, limit, check); stageFileErr != nil {
		return false, stageFileErr
	}
	err = d.Root.Link(tmp, key+"/"+name)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	return err == nil, err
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
// concurrent attaches, check all references and call Root.RemoveAll(key)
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
		if !entry.IsDir() || !d.owns(key) {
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
