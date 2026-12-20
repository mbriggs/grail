// Command generate-secrets creates Campfire deployment keys once.
package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/mbriggs/grail/webpush"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("Campfire secret generation failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	pushOnly := len(args) > 0 && args[0] == "--push-only"
	if pushOnly {
		args = args[1:]
	}
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: generate-secrets [--push-only] NEW_FILE")
	}
	public, private, err := webpush.GenerateKey()
	if err != nil {
		return err
	}
	// #nosec G703 -- NEW_FILE is a local operator path. O_EXCL refuses existing files and symlinks.
	file, err := os.OpenFile(args[0], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	var keys string
	if !pushOnly {
		var root [64]byte
		rand.Read(root[:])
		keys = fmt.Sprintf("SECRET_KEY_BASE=%x\n", root)
	}
	_, err = fmt.Fprintf(file, "%sVAPID_PUBLIC_KEY=%s\nVAPID_PRIVATE_KEY=%s\n", keys, public, private)
	return errors.Join(err, file.Close())
}
