package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func writeKey(dir string) error {
	var key [32]byte
	rand.Read(key[:])
	return os.WriteFile(dir+"/key", key[:], 0600)
}

func upgrade(r runner) error {
	if os.Getenv("GRAIL_TEST_URL") != "" {
		return errors.New("unset GRAIL_TEST_URL for disposable upgrade checks")
	}
	dir := r.tmp + "/upgrade"
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := writeKey(dir); err != nil {
		return err
	}
	r = r.with("GOWORK=off", "UPGRADE_CHAIN=1", "GRAIL_UPGRADE_POOL=", "GRAIL_UPGRADE_URL=postgres://grail@/postgres?host="+r.tmp+"&sslmode=disable")
	if err := buildVersions(r, dir); err != nil {
		return err
	}
	for _, suite := range []string{"TestUpgrade", "TestPostgresUpgrade"} {
		if err := rolling(r, dir, suite); err != nil {
			return err
		}
	}
	return nil
}

func rolling(r runner, dir, suite string) error {
	ctx, cancel := context.WithTimeout(r.ctx, 3*time.Minute)
	defer cancel()
	r.ctx = ctx
	phase := func(name, bin string) error {
		cmd := r.with("PHASE="+name).command("go", "tool", "test2json", "-p", "upgrade", dir+"/"+bin, "-test.v=test2json", "-test.timeout=90s", "-test.run=^"+suite+"$")
		cmd.Dir = dir
		return r.check(cmd, []string{"-no-skips", "-require", "upgrade." + suite})
	}
	if err := phase("ancestor", "ancestor"); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- phase("old", "old") }()
	for {
		select {
		case err := <-done:
			return errors.Join(err, errors.New("old binary exited before readiness"))
		case <-time.After(100 * time.Millisecond):
			if _, err := os.Stat(dir + "/" + suite + ".ready"); err == nil {
				if err := phase("new", "new"); err != nil {
					cancel()
					return errors.Join(err, <-done)
				}
				if err := <-done; err != nil {
					return err
				}
				return phase("cutover", "new")
			}
		}
	}
}

func buildVersions(r runner, dir string) error {
	tests, err := filepath.Abs("tools/testdata/upgrade")
	if err != nil {
		return err
	}
	for _, v := range [][3]string{
		{"ancestor", setting("GRAIL_N2", "../grail-upgrade-prior"), "f77fbe824621e128f32f4d1d5ddad9c4cfc54263"},
		{"old", setting("GRAIL_N1", "../grail-upgrade-n1"), "42190d22ec60ffbf2933fad32e89fe8b04b11fcf"}, {"new", ".", ""}} {
		if v[2] != "" {
			rev, err := r.command("git", "-C", v[1], "rev-parse", "HEAD").Output()
			if err != nil || strings.TrimSpace(string(rev)) != v[2] {
				return errors.Join(err, fmt.Errorf("need %s at %s", v[1], v[2]))
			}
			if err := r.run("git", "-C", v[1], "diff", "--quiet", "HEAD", "--"); err != nil {
				return err
			}
		}
		adapter := "/current_test.go"
		if v[2] != "" {
			adapter = "/legacy_test.go"
		}
		if err := r.run("go", "-C", v[1], "test", "-mod=readonly", "-c", "-o", dir+"/"+v[0], tests+"/upgrade_test.go", tests+"/postgres_test.go", tests+adapter); err != nil {
			return err
		}
	}
	return nil
}
