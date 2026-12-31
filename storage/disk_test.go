package storage_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/storage"
)

func newDisk(t *testing.T) (storage.Disk, string) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, root) })
	disk := storage.Disk{Root: root, Prefix: "photo-"}
	key, err := disk.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	return disk, key
}

func TestDiskPublication(t *testing.T) {
	d, key := newDisk(t)
	rejected := errors.New("rejected")
	for _, tc := range []struct {
		src   io.Reader
		check func(io.Reader, int64) error
		want  error
		name  string
	}{
		{name: "empty", src: strings.NewReader(""), want: storage.ErrInvalidUpload},
		{name: "overflow", src: strings.NewReader("abcd"), want: storage.ErrInvalidUpload},
		{name: "interrupted", src: io.MultiReader(strings.NewReader("a"), iotest.ErrReader(io.ErrUnexpectedEOF)), want: io.ErrUnexpectedEOF},
		{name: "invalid", src: strings.NewReader("abc"), check: func(io.Reader, int64) error { return rejected }, want: rejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created, err := d.Publish(key, "original", tc.src, 3, tc.check)
			if created || !errors.Is(err, tc.want) {
				t.Fatalf("created=%v err=%v", created, err)
			}
			if files, err := fs.ReadDir(d.Root.FS(), key); err != nil || len(files) != 0 {
				t.Fatalf("files=%v err=%v", files, err)
			}
		})
	}
	// Interleave another publisher at the last point before linking.
	created, err := d.Publish(key, "original", strings.NewReader("abc"), 3, func(r io.Reader, _ int64) error {
		data, err := io.ReadAll(r)
		if err != nil || string(data) != "abc" {
			t.Fatal(string(data), err)
		}
		if _, statErr := d.Root.Stat(key + "/original"); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatal("visible before validation", statErr)
		}
		ok, err := d.Publish(key, "original", strings.NewReader("xyz"), 3, nil)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		return nil
	})
	if err != nil || created {
		t.Fatal("replaced completed file", created, err)
	}
	if data, err := d.Root.ReadFile(key + "/original"); err != nil || string(data) != "xyz" {
		t.Fatal(string(data), err)
	}
}

func TestDiskPurge(t *testing.T) {
	d, key := newDisk(t)
	now := time.Now().Add(time.Hour)
	if err := d.Sweep(time.Time{}, func(string) error { t.Fatal("visited fresh reservation"); return nil }); err != nil {
		t.Fatal(err)
	}
	retired := errors.New("reference check failed")
	if err := d.Sweep(now, func(string) error { return retired }); !errors.Is(err, retired) {
		t.Fatal(err)
	}
	// The sweeper wins while the publisher has a staged file.
	created, err := d.Publish(key, "preview.png", strings.NewReader("png"), 3, func(io.Reader, int64) error {
		return d.Sweep(now, func(k string) error {
			if k != key {
				t.Fatal(k)
			}
			return d.Root.RemoveAll(k)
		})
	})
	if created || !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(created, err)
	}
	if _, err := d.Root.Stat(key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("resurrected key", err)
	}
}

func TestDiskNames(t *testing.T) {
	d, key := newDisk(t)
	for _, name := range []string{"", "..", "a/b.png", "../other.png", "original", "preview", "/original", "a\\b.png"} {
		if err := d.Sweep(time.Now(), func(string) error { return nil }, name); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("retired %q: %v", name, err)
		}
		if name != "original" {
			if _, err := d.Publish(key, name, strings.NewReader("x"), 1, nil); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("name %q: %v", name, err)
			}
		}
	}
	other := storage.Disk{Root: d.Root, Prefix: "other-"}
	if _, err := other.Publish(key, "original", strings.NewReader("x"), 1, nil); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
	if err := other.Sweep(time.Now().Add(time.Hour), func(string) error { t.Fatal("crossed prefixes"); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := (storage.Disk{Root: d.Root, Prefix: "../"}).Reserve(); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestSweepCleansOldFilesInRecentReservation(t *testing.T) {
	d, key := newDisk(t)
	if _, err := d.Publish(key, "old.png", strings.NewReader("old"), 10, nil); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := d.Root.Chtimes(key+"/old.png", old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Publish(key, "new.png", strings.NewReader("new"), 10, nil); err != nil {
		t.Fatal(err)
	}
	visited := false
	if err := d.Sweep(time.Now().Add(-time.Minute), func(string) error { visited = true; return nil }, "old.png", "new.png"); err != nil {
		t.Fatal(err)
	}
	if visited {
		t.Fatal("visited recent reservation")
	}
	if _, err := d.Root.Stat(key + "/old.png"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old variant remains: %v", err)
	}
	f, err := d.Root.Open(key + "/new.png")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "new" {
		t.Fatalf("recent variant: %q %v", data, err)
	}
}

// Without a sync, a power cut can lose the directory that a record's key names. A root
// that can't be opened stands in for a failed sync.
func TestDiskReportsUnsyncedKey(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can open any directory")
	}
	dir := t.TempDir()
	root, openErr := os.OpenRoot(dir)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer testcases.Close(t, root)
	if err := os.Chmod(dir, 0300); err != nil { //nolint:gosec // A directory needs its execute bit.
		t.Fatal(err)
	}
	_, err := storage.Disk{Root: root}.Reserve()
	if restoreErr := os.Chmod(dir, 0700); restoreErr != nil { //nolint:gosec // A directory needs its execute bit.
		t.Fatal(restoreErr)
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Error(err)
	}
}
