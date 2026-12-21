package testcases

import (
	"io/fs"
	"os"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDescriptorSnapshot(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	name := strconv.FormatUint(uint64(r.Fd()), 10)
	if !descriptorOpen(name) {
		t.Error("missing pipe")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	if descriptorOpen(name) || descriptorOpen("invalid") {
		t.Fatal("counted a closed slot")
	}
}

// A kqueue can reject stat even though F_GETFD succeeds. It must be counted
// in both the starting snapshot and the final leak report.
func TestDescriptorSnapshotKqueue(t *testing.T) {
	fd, err := unix.Kqueue()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := unix.Close(fd); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	name := strconv.Itoa(fd)
	live := make(map[string]fs.FileMode)
	count := descriptorSnapshot(live)
	if _, found := live[name]; !found || count != len(live) {
		t.Fatalf("snapshot missed open kqueue %s: %v", name, live)
	}
}
