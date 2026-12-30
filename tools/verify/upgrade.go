package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// deployed is the newest commit that a real application runs. Move it with each deploy, so
// that the check covers the next one. GRAIL_DEPLOYED tries another.
const deployed = "a3eec737e374855f106336f1f29e4aea2ee33462"

const upgradeTests = "./tools/testdata/upgrade"

// upgrade runs the deployed program next to this checkout's on shared databases.
func upgrade(r runner) error {
	commit := os.Getenv("GRAIL_DEPLOYED")
	if commit == "" {
		commit = deployed
	}
	dir, old := r.tmp+"/upgrade", r.tmp+"/deployed"
	if err := errors.Join(os.Mkdir(dir, 0700), os.Mkdir(old, 0700)); err != nil {
		return err
	}
	if err := r.run("git", "archive", "-o", old+".tar", commit); err != nil {
		return err
	}
	if err := r.run("tar", "-xf", old+".tar", "-C", old); err != nil {
		return err
	}
	for name, source := range map[string]string{"old": old, "new": "."} {
		if err := r.with("GOWORK=off").run("go", "-C", source, "test", "-trimpath", "-c", "-o", filepath.Join(dir, name), upgradeTests); err != nil {
			return err
		}
	}
	return deploy(r.with("UPGRADE_POOL=", "UPGRADE_URL=postgres://grail@/postgres?host="+r.tmp+"&sslmode=disable"), dir)
}

// deploy starts the new program in dir while the old one serves, then leaves the new one alone.
func deploy(r runner, dir string) error {
	var key [32]byte
	rand.Read(key[:])
	if err := os.WriteFile(dir+"/key", key[:], 0600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.ctx, 3*time.Minute)
	defer cancel()
	r.ctx = ctx
	phase := func(name, program string) error {
		r := r
		r.packages = map[string]int64{} // Two phases run at once.
		return r.in(dir).with("PHASE="+name).test(nil, "go", "tool", "test2json", "-p", "upgrade", dir+"/"+program, "-test.v=test2json", "-test.timeout=90s")
	}
	done := make(chan error, 1)
	go func() { done <- phase("old", "old") }()
	for {
		select {
		case err := <-done:
			return errors.Join(err, errors.New("the old program ended before the new one started"))
		case <-time.After(100 * time.Millisecond):
		}
		ready, err := filepath.Glob(dir + "/*.ready")
		if err != nil {
			return err
		}
		if len(ready) < 2 { // PostgreSQL and SQLite
			continue
		}
		if err := phase("new", "new"); err != nil {
			cancel()
			return errors.Join(err, <-done)
		}
		if err := <-done; err != nil {
			return err
		}
		return phase("after", "new")
	}
}
