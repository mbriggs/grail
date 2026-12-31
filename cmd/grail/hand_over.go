package main

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// calledFrom is the directory where someone typed the command. An application's
// bin/grail sets it, so its own grail knows that it is the one to run.
const calledFrom = "GRAIL_CALLED_FROM"

// handOver replaces an installed grail with the bin/grail of the application around the
// current directory, which knows its database and has the version in its go.mod. It
// returns when this program should run the command itself.
func handOver(args []string) error {
	command := args
	for len(command) > 0 && command[0] == "--sqlite" {
		command = command[1:]
	}
	if from := os.Getenv(calledFrom); from != "" {
		// The server starts other programs. Don't let them think they are this one.
		if err := os.Unsetenv(calledFrom); err != nil {
			return err
		}
		if len(command) > 0 && (command[0] == "lint" || command[0] == "fmt") {
			return os.Chdir(from) // They take files from where the caller is.
		}
		return nil
	}
	if len(command) == 0 || slices.Contains([]string{"new", "help", "-h", "--help"}, command[0]) {
		return nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err := findApplication(dir)
	if err != nil || root == "" {
		return err
	}
	script := filepath.Join(root, "bin", "grail")
	info, err := os.Stat(script)
	if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
		return nil
	}
	if err != nil {
		return err
	}
	return syscall.Exec(script, append([]string{script}, args...), append(os.Environ(), calledFrom+"="+dir)) //nolint:gosec // The user's own application, as with bin/grail.
}
