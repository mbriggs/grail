package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// A record is one line of the timing history.
type record struct {
	Started  time.Time        `json:"started"`
	Parts    map[string]int64 `json:"parts_ms"`
	Packages map[string]int64 `json:"packages_ms,omitempty"`
	Run      string           `json:"run"`
	Revision string           `json:"revision"`
	Platform string           `json:"platform"`
	Go       string           `json:"go"`
	Failed   []string         `json:"failed,omitempty"`
	MS       int64            `json:"ms"`
	Times    int              `json:"times"`
	Dirty    bool             `json:"dirty"`
}

func stateFile(name string) (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".local", "state")
	}
	dir = filepath.Join(dir, "grail")
	return filepath.Join(dir, name), os.MkdirAll(dir, 0700) //nolint:gosec // The user's own state folder.
}

func open(name string, flags int) (*os.File, error) {
	path, err := stateFile(name)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(path, flags|os.O_CREATE, 0600) //nolint:gosec // The user's own state folder.
}

func (entry record) save() error {
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	file, err := open("verify.jsonl", os.O_APPEND|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, err = file.Write(append(line, '\n'))
	return errors.Join(err, file.Close())
}

// lastPassed returns the commit of the last whole slow run that passed on this machine.
func lastPassed() (string, error) {
	path, err := stateFile("verify.jsonl")
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path) //nolint:gosec // The user's own state folder.
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	revision := ""
	for line := range bytes.Lines(data) {
		var entry record
		if err := json.Unmarshal(line, &entry); err != nil {
			return "", err
		}
		if entry.Run == "slow" && len(entry.Failed) == 0 {
			revision = entry.Revision
		}
	}
	return revision, nil
}

// lock waits until no other checkout verifies, since two runs would slow each other down
// enough to fail. Closing the file releases it, even if the process dies.
func lock(ctx context.Context, out io.Writer) (func(), error) {
	file, err := open("verify.lock", os.O_RDWR)
	if err != nil {
		return nil, err
	}
	release := func() { _ = file.Close() }
	for waited := false; ; waited = true {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return release, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			release()
			return nil, err
		}
		if !waited {
			_, _ = fmt.Fprintln(out, "waiting for another run")
		}
		select {
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
