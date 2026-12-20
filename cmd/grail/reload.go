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

func (c cli) watchServer(ctx context.Context, dir, addr, worker string, files sourceTree, current serverBuild) error {
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	// Windows locks the executable while it runs. Alternate two build directories.
	slot := "b"
	var pending sourceTree
	for {
		select {
		case err := <-current.done:
			return current.waitRemaining(err)
		case <-ctx.Done():
			current.stop()
			return current.wait()
		case <-timer.C:
			next, stable := c.stableSources(files, pending)
			if !stable {
				pending = next
				continue
			}
			files, pending = next, nil
			replacement, snapshot, ok := c.rebuildServer(ctx, filepath.Join(dir, slot), addr, worker)
			files = chooseSnapshot(snapshot, files)
			if !ok {
				continue
			}
			// An edit during a slow build should not trigger two restarts.
			latest, err := c.serverSources()
			if err != nil || !maps.Equal(latest, files) {
				replacement.stop()
				pending = latest
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
				}
				continue
			}
			current.stop()
			if err := current.wait(); err != nil || ctx.Err() != nil {
				replacement.stop()
				return err
			}
			if slot == "b" {
				slot = "a"
			} else {
				slot = "b"
			}
			current = replacement
			current.start()
		}
	}
}

func buildInput(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "_test.go") {
		return false
	}
	if !strings.HasSuffix(name, ".go") && name != "queries.sql" && name != "go.mod" && name != "go.sum" && name != "grail.json" {
		return false
	}
	return true
}

// Both binaries must build before the healthy pair is interrupted.
func (c cli) rebuildServer(ctx context.Context, dir, addr, worker string) (serverBuild, sourceTree, bool) {
	if err := c.refreshQueries(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "keeping previous build:", err)
		return serverBuild{}, nil, false
	}
	// Account for generated Go without losing saves during compilation.
	snapshot, err := c.serverSources()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return serverBuild{}, nil, false
	}
	replacement, err := c.compileServer(ctx, dir, addr, worker, true)
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "keeping previous build:", err)
	}
	return replacement, snapshot, err == nil
}

func (b serverBuild) waitRemaining(err error) error {
	for i := 1; i < len(b.processes); i++ {
		err = errors.Join(err, <-b.done)
	}
	return err
}

func chooseSnapshot(snapshot, previous sourceTree) sourceTree {
	if snapshot == nil {
		return previous
	}
	return snapshot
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
