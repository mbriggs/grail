package sourcefile_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/mbriggs/grail/internal/sourcefile"
	"github.com/mbriggs/grail/internal/testcases"
)

func openDir(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, root) })
	return root
}

func write(data string) func(*os.File) error {
	return func(f *os.File) error {
		_, err := f.WriteString(data)
		return err
	}
}

func TestPublish(t *testing.T) {
	t.Parallel()
	dir := openDir(t, t.TempDir())
	const name = "schema.sql"
	publish := func(data string) {
		t.Helper()
		if err := sourcefile.Publish(dir, name, 0644, write(data), bytes.Equal); err != nil {
			t.Fatal(err)
		}
	}
	publish("before")
	original, err := dir.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	publish("before")
	if info, err := dir.Stat(name); err != nil || !os.SameFile(original, info) {
		t.Fatal("rewrote unchanged file", err)
	}
	for _, fault := range []error{syscall.ENOSPC, fs.ErrPermission, fs.ErrNotExist} {
		err := sourcefile.Publish(dir, name, 0644, func(f *os.File) error {
			if _, err := f.WriteString("partial"); err != nil {
				return err
			}
			return fault
		}, nil)
		if !errors.Is(err, fault) {
			t.Errorf("lost %v: %v", fault, err)
		}
		if data, err := dir.ReadFile(name); err != nil || string(data) != "before" {
			t.Fatalf("published partial file: %q, %v", data, err)
		}
	}
	if err := sourcefile.Publish(dir, name, 0644, (*os.File).Close, nil); err == nil {
		t.Fatal("published closed staging file")
	}
	if files, err := fs.ReadDir(dir.FS(), "."); err != nil || len(files) != 1 {
		t.Fatalf("staging files left behind: %v %v", files, err)
	}
	publish("after")
	if data, err := dir.ReadFile(name); err != nil || string(data) != "after" {
		t.Fatalf("replacement: %q, %v", data, err)
	}
}

func TestInterruptedPublish(t *testing.T) {
	const env = "GRAIL_TEST_PUBLISH_DIR"
	const name = "records.gen.go"
	if path := os.Getenv(env); path != "" {
		root := openDir(t, path)
		err := sourcefile.Publish(root, name, 0600, func(f *os.File) error {
			if _, err := f.WriteString("incomplete"); err != nil {
				return err
			}
			return testcases.AwaitKill(t.Context())
		}, nil)
		t.Fatalf("child returned from publication: %v", err)
	}
	dir := t.TempDir()
	root := openDir(t, dir)
	if err := root.WriteFile(name, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := testcases.KillChild(t.Context(), t.Name(), env+"="+dir); err != nil {
		t.Fatal(err)
	}
	if data, err := root.ReadFile(name); err != nil || string(data) != "previous" {
		t.Fatalf("interrupted publication: %q %v", data, err)
	}
	if err := sourcefile.Publish(root, name, 0600, write("complete"), nil); err != nil {
		t.Fatal(err)
	}
	if data, err := root.ReadFile(name); err != nil || string(data) != "complete" {
		t.Fatalf("retry: %q %v", data, err)
	}
}

func TestChangedParent(t *testing.T) {
	tree := openDir(t, t.TempDir())
	if err := tree.Mkdir("generated", 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("generated", "model.go")
	err := sourcefile.Publish(tree, path, 0600, func(f *os.File) error {
		if err := tree.Rename("generated", "original"); err != nil {
			return err
		}
		if err := tree.Mkdir("generated", 0700); err != nil {
			return err
		}
		return write("model")(f)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("write followed changed parent: %v", err)
	}
	if data, err := tree.ReadFile("original/model.go"); err != nil || string(data) != "model" {
		t.Fatalf("lost write in original parent: %q, %v", data, err)
	}
}
