package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Resolve application commands against the nearest Grail project. Formatting,
// linting and project creation deliberately keep the caller's working directory.
func (c cli) applicationRoot(command string) (string, error) {
	switch command {
	case "generate", "g", "server", "s", "routes":
	default:
		if !strings.HasPrefix(command, "db:") && !strings.HasPrefix(command, "jobs:") {
			return c.dir, nil
		}
	}
	start, err := c.workdir()
	if err != nil {
		return "", err
	}
	for dir := start; ; dir = filepath.Dir(dir) {
		for _, name := range []string{"grail.json", "db/migrate", "go.mod", ".git"} {
			_, err := os.Lstat(filepath.Join(dir, name))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return "", err
			}
			switch name {
			case "grail.json", "db/migrate":
				return dir, nil
			default:
				return c.dir, nil
			}
		}
		if filepath.Dir(dir) == dir {
			return c.dir, nil
		}
	}
}

// Only the generators and new take a boolean --sqlite. Database commands
// use --sqlite FILE, which must stay paired with its value.
func sqlitePosition(args []string) ([]string, error) {
	if len(args) < 2 {
		return args, nil
	}
	switch args[0] {
	case "new", "generate", "g":
	default:
		return args, nil
	}
	end := len(args)
	if i := slices.Index(args, "--"); i >= 0 {
		end = i
	}
	at := slices.Index(args[:end], "--sqlite")
	if at < 0 {
		return args, nil
	}
	if slices.Contains(args[at+1:end], "--sqlite") {
		return nil, fmt.Errorf("duplicate --sqlite")
	}
	out := slices.Delete(slices.Clone(args), at, at+1)
	dest := 1
	if args[0] != "new" {
		if len(out) < 2 {
			return nil, fmt.Errorf("expected a generator after %s", args[0])
		}
		dest = 2
	}
	return slices.Insert(out, dest, "--sqlite"), nil
}
