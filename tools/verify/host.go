//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Independent runs share the host and Linux VM, including across worktrees.
// Keep the inode between runs. Closing the file (even on exit) releases flock.
func hostSlot(ctx context.Context, tier string, out io.Writer) (func(), error) {
	if tier == "fast" || os.Getenv("GRAIL_VERIFY_INNER") == "1" {
		return func() {}, nil
	}
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "verify.lock"), os.O_CREATE|os.O_RDWR, 0600) //nolint:gosec // Local per-user verifier state.
	if err != nil {
		return nil, err
	}
	release := func() { _ = f.Close() }
	if err = waitForHost(ctx, f, out); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func waitForHost(ctx context.Context, f *os.File, out io.Writer) error {
	start := time.Now()
	next := start
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		if now := time.Now(); !now.Before(next) {
			_, _ = fmt.Fprintf(out, "WAIT another local verification is running (%s)\n", now.Sub(start).Round(time.Second))
			next = now.Add(time.Minute)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
