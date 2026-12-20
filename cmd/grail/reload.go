package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type sourceStamp struct {
	modified time.Time
	size     int64
}

type sourceTree map[string]sourceStamp

// Views already reload per request. A template save must not restart the worker.
func (c cli) serverSources() (sourceTree, error) {
	files := sourceTree{}
	root := c.dir
	if root == "" {
		root = "."
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "tmp" || name == "testdata") {
				return fs.SkipDir
			}
			return nil
		}
		if !buildInput(name) {
			return nil
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		files[path] = sourceStamp{info.ModTime(), info.Size()}
		return nil
	})
	return files, err
}

type serverBuild struct {
	stop      context.CancelFunc
	done      chan error
	processes []*exec.Cmd
}

func (b serverBuild) start() {
	for _, cmd := range b.processes {
		go func() {
			err := serveProcess(cmd)
			b.stop()
			b.done <- err
		}()
	}
}

func (b serverBuild) wait() error {
	var err error
	for range b.processes {
		err = errors.Join(err, <-b.done)
	}
	return err
}

func (b serverBuild) drain() error {
	if b.stop == nil {
		return nil // Still waiting for the first successful build.
	}
	b.stop()
	return b.wait()
}

func (c cli) watchServer(ctx context.Context, dir, addr, worker string) error {
	files, err := c.serverSources()
	if err != nil {
		return err
	}
	// Windows locks the executable while it runs. Alternate two build directories.
	slot := "a"
	var current serverBuild
	for {
		build, snapshot, err := c.rebuildServer(ctx, filepath.Join(dir, slot), addr, worker)
		if snapshot != nil {
			files = snapshot
		}
		if err != nil {
			if ctx.Err() != nil {
				return current.drain()
			}
			if fatal := current.buildFailure(err, files, snapshot == nil); fatal != nil {
				return fatal
			}
		} else if build.done != nil {
			drainErr := current.drain()
			if ctx.Err() != nil {
				build.stop()
				return drainErr
			}
			if drainErr != nil {
				fmt.Fprintln(os.Stderr, "previous server exited:", drainErr)
			}
			current = build
			current.start()
			slot = nextBuildSlot(slot)
		}
		files, err = c.waitForEdit(ctx, current, files)
		if files == nil {
			return err
		}
	}
}

func (b serverBuild) buildFailure(err error, files sourceTree, generation bool) error {
	if b.done != nil {
		fmt.Fprintln(os.Stderr, "keeping previous build:", err)
		return nil
	}
	// Source edits can repair invalid SQL and compiler errors. Report setup
	// failures such as a missing tool or a non-executable package directly.
	if _, compiler := errors.AsType[*exec.ExitError](err); len(files) == 0 || !generation && !compiler {
		return err
	}
	fmt.Fprintln(os.Stderr, "waiting for a source edit before starting:", err)
	return nil
}

func (c cli) waitForEdit(ctx context.Context, current serverBuild, files sourceTree) (sourceTree, error) {
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	var pending sourceTree
	for {
		select {
		case err := <-current.done:
			return nil, current.waitRemaining(err)
		case <-ctx.Done():
			return nil, current.drain()
		case <-timer.C:
			next, stable := c.stableSources(files, pending)
			if stable {
				return next, nil
			}
			pending = next
		}
	}
}

func nextBuildSlot(current string) string {
	if current == "b" {
		return "a"
	}
	return "b"
}

func buildInput(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "_test.go") {
		return false
	}
	return strings.HasSuffix(name, ".go") || name == "queries.sql" || name == "go.mod" || name == "go.sum" || name == "grail.json"
}

// Both binaries must build before the healthy pair is interrupted.
func (c cli) rebuildServer(ctx context.Context, dir, addr, worker string) (serverBuild, sourceTree, error) {
	snapshot, err := c.refreshedSources(ctx)
	if err != nil {
		return serverBuild{}, nil, err
	}
	replacement, err := c.compileServer(ctx, dir, addr, worker, true)
	if err != nil {
		return serverBuild{}, snapshot, err
	}
	// Coalesce edits made during generation or compilation, including startup.
	latest, err := c.serverSources()
	if err != nil || !maps.Equal(latest, snapshot) {
		replacement.stop()
		return serverBuild{}, snapshot, err
	}
	return replacement, snapshot, nil
}

func (b serverBuild) waitRemaining(err error) error {
	for i := 1; i < len(b.processes); i++ {
		err = errors.Join(err, <-b.done)
	}
	return err
}

func (c cli) stableSources(files, pending sourceTree) (sourceTree, bool) {
	next, err := c.serverSources()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return pending, false
	}
	if maps.Equal(files, next) {
		return nil, false
	}
	if !maps.Equal(pending, next) {
		return next, false
	}
	return next, true
}
