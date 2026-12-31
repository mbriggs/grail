package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var endures = part{name: "endurance", run: endurance, needs: database, database: true}

// linuxPart is endurance itself on Linux, which tells how much memory a process holds.
func linuxPart(system string) part {
	if system == "linux" {
		return endures
	}
	return part{name: "linux", run: linux, needs: "docker|podman"}
}

// Linux waits for the disk on every write that has to last, unlike macOS. The tests would
// then queue for it, so only the servers under load use it.
const inLinux = `uname -srm && go version && TMPDIR=/memory bin/verify "$@" tests drivers upgrade && exec bin/verify "$@" endurance`

// linux runs parts of this program on this checkout in a container, since applications run
// on Linux. The container can only write to its own files and the build cache.
func linux(r runner) error {
	version := strings.TrimPrefix(runtime.Version(), "go")
	if err := r.run(container(), "build", "-t", "grail-linux:local", "--build-arg=GO="+version, "tools/verify/linux"); err != nil {
		return err
	}
	// The drivers have a module of their own, and the container has no network.
	if err := r.with("GOWORK=off").run("go", "-C", "record/sqlite/testdata/drivers", "mod", "download"); err != nil {
		return err
	}
	dir, dirErr := os.Getwd()
	repository, gitErr := r.read("git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	modules, goErr := r.read("go", "env", "GOMODCACHE")
	if err := errors.Join(dirErr, gitErr, goErr); err != nil {
		return err
	}
	// Its logs go straight to this folder, so they survive however the run ends.
	logs := filepath.Join(r.logs, "linux")
	if err := os.Mkdir(logs, 0700); err != nil {
		return err
	}
	if err := os.Chmod(logs, 0777); err != nil { //nolint:gosec // The container has another user, and the folder around it is private.
		return err
	}
	id := "grail-linux-" + rand.Text()
	args := []string{"run", "--name=" + id, "--init", "--network=none", "--shm-size=1g", "--workdir=" + dir,
		"-v", "grail-linux-cache:/cache", "-v", dir + ":" + dir + ":ro",
		"-v", modules + ":/modules:ro", "-e", "GOMODCACHE=/modules", "-e", "GRAIL_DEPLOYED",
		"--tmpfs=/memory:exec,mode=1777", "-e", "GOTMPDIR=/tmp",
		"-v", logs + ":/logs", "-e", "GRAIL_LOGS=/logs",
	}
	if !strings.HasPrefix(repository, dir+string(filepath.Separator)) { // A worktree's is elsewhere.
		args = append(args, "-v", repository+":"+repository+":ro")
	}
	args = append(args, "grail-linux:local", "sh", "-c", inLinux, "verify", fmt.Sprintf("-times=%d", r.times))
	return errors.Join(r.run(container(), args...), r.discard(id, nil))
}
