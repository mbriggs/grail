package testcases

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"testing"
	"time"

	"go.uber.org/goleak"
)

// Run checks resources after test cleanups and process-wide pool shutdown.
func Run(m *testing.M, cleanup func()) int {
	// The first pollable file initializes the runtime's process-wide
	// kqueue or epoll descriptor. Include it in both snapshots.
	reader, writer, err := os.Pipe()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = reader.Close()
	_ = writer.Close()
	// On Darwin the first signal subscription also allocates a permanent pipe.
	_, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	stop()
	before := descriptors()
	started := goleak.IgnoreCurrent()
	code := m.Run()
	return finish(code, started, before, cleanup)
}

func finish(code int, started goleak.Option, before int, cleanup func()) int {
	if cleanup != nil {
		cleanup()
	}
	http.DefaultClient.CloseIdleConnections()
	if code != 0 {
		return code
	}
	err := goleak.Find(started)
	if err == nil {
		err = checkDescriptors(before)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func checkDescriptors(before int) error {
	if before < 0 {
		return nil
	}
	// A finalizer or an asynchronously closing socket can outlive its test.
	for tries := 0; tries < 5; tries++ {
		if after := descriptors(); after >= 0 && after <= before {
			return nil
		}
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
	}
	live := make(map[string]fs.FileMode)
	if after := descriptorSnapshot(live); after < 0 || after > before {
		return fmt.Errorf("open descriptors before tests: %d, after cleanup: %d, live descriptors: %v", before, after, live)
	}
	return nil
}

func descriptors() int { return descriptorSnapshot(nil) }

// The final check records descriptor numbers and modes without exposing paths.
// ReadDir closes its own descriptors before we look up the live entries.
func descriptorSnapshot(live map[string]fs.FileMode) int {
	dir := "/proc/self/fd"
	if runtime.GOOS == "darwin" {
		dir = "/dev/fd"
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return -1
	}
	root := os.DirFS(dir)
	count := 0
	for _, file := range files {
		if !descriptorOpen(file.Name()) {
			continue
		}
		count++
		if live != nil {
			var mode fs.FileMode
			if info, statErr := fs.Stat(root, file.Name()); statErr == nil {
				mode = info.Mode()
			}
			live[file.Name()] = mode
		}
	}
	return count
}
