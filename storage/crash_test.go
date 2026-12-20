package storage_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/storage"
)

type stoppedUpload struct{ ctx context.Context } //nolint:containedctx // The upload checkpoint waits for the child test to stop.

func (s stoppedUpload) Read([]byte) (int, error) { return 0, testcases.AwaitKill(s.ctx) }

func TestDiskUploadCrash(t *testing.T) {
	if path := os.Getenv("GRAIL_STOP_UPLOAD"); path != "" {
		root, err := os.OpenRoot(path)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, root)
		disk := storage.Disk{Root: root, Prefix: "photo-"}
		body := io.MultiReader(strings.NewReader("partial"), stoppedUpload{t.Context()})
		created, err := disk.Publish(os.Getenv("GRAIL_UPLOAD_KEY"), "original", body, 1024, nil)
		t.Fatalf("upload ended before kill: created=%v, err=%v", created, err)
	}
	disk, key := newDisk(t)
	if err := testcases.KillChild(t.Context(), t.Name(), "GRAIL_STOP_UPLOAD="+disk.Root.Name(), "GRAIL_UPLOAD_KEY="+key); err != nil {
		t.Fatal(err)
	}
	if _, err := disk.Stat(t.Context(), key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("interrupted upload visible as original: %v", err)
	}
	// Insist that a write reached disk before the child died. An empty
	// reservation cannot demonstrate recovery of an abandoned staging file.
	files, err := fs.ReadDir(disk.Root.FS(), key)
	if err != nil || len(files) != 1 {
		t.Fatalf("staged files: %v, %v", files, err)
	}
	tmp := key + "/" + files[0].Name()
	read := func(name, want string) {
		t.Helper()
		got, readErr := disk.Root.ReadFile(name)
		if readErr != nil || string(got) != want {
			t.Fatalf("%s = %q, %v, want %q", name, got, readErr, want)
		}
	}
	read(tmp, "partial")
	created, err := disk.Put(t.Context(), key, []byte("complete"))
	if !created || err != nil {
		t.Fatalf("retry: created=%v, err=%v", created, err)
	}
	visit := func(string) error { return nil }
	if err = disk.Sweep(time.Time{}, visit); err != nil {
		t.Fatal(err)
	}
	read(tmp, "partial")
	if err = disk.Sweep(time.Now().Add(time.Hour), visit); err != nil {
		t.Fatal(err)
	}
	if _, err = disk.Root.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("abandoned staging file remains: %v", err)
	}
	read(key+"/original", "complete")
}
