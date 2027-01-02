package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mbriggs/grail/recordgen"
)

// readQueries also names the files, for an error about any of them.
func (c cli) readQueries(output string) (string, recordgen.QueryFile, error) {
	dir := filepath.Dir(output)
	file, err := recordgen.ReadQueries(c.path(dir))
	path := filepath.Join(dir, "queries.sql")
	if len(file.Topics) > 0 {
		path += " or " + filepath.Join(dir, "*.queries.sql")
	}
	return path, file, err
}

// Refresh once before building either process. Unchanged SQL needs no database.
func (c cli) refreshQueries(ctx context.Context) error {
	if env := c.getenv("GRAIL_ENV"); env != "" && env != "development" {
		return nil
	}
	path, err := c.staleQueries()
	if err != nil || path == "" {
		return err
	}
	newer := c.newerTool(ctx)
	if newer == "" {
		err = c.command(ctx, []string{"db:generate"})
	} else {
		err = c.generateWith(ctx, newer)
	}
	if err != nil {
		return fmt.Errorf("refresh %s: %w", path, err)
	}
	return nil
}

// newerTool finds the application's own Grail if it isn't this one, such as after an
// update while the server ran. Records must come from the Grail that the app is built with.
func (c cli) newerTool(ctx context.Context) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	find := exec.CommandContext(ctx, "go", "tool", "-n", "grail") // Builds it if needed.
	find.Dir, find.Env = c.dir, c.environ()
	out, err := find.Output()
	tool := strings.TrimSpace(string(out))
	if err != nil || tool == "" || sameFile(tool, exe) {
		return "" // An app without the tool uses the Grail that serves it.
	}
	return tool
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

func (c cli) generateWith(ctx context.Context, tool string) error {
	cmd := exec.CommandContext(ctx, tool, "db:generate") // #nosec G204 -- Go built this tool from the app's go.mod.
	cmd.Dir, cmd.Env = c.dir, c.environ()
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	if path, err := c.staleQueries(); err != nil || path != "" {
		return errors.Join(errOldServer, err)
	}
	return nil
}

var errOldServer = errors.New("Grail changed since this server started. Restart bin/grail server") //nolint:staticcheck // The browser shows it as a sentence.

// Snapshot generated Go first, then verify its SQL inputs. An edit that
// landed during generation must trigger another build even if the Go
// compiler never saw a changed file.
func (c cli) refreshedSources(ctx context.Context) (sourceTree, error) {
	if err := c.refreshQueries(ctx); err != nil {
		return nil, err
	}
	return c.checkedSources()
}

func (c cli) checkedSources() (sourceTree, error) {
	files, err := c.serverSources()
	if err != nil {
		return nil, err
	}
	path, err := c.staleQueries()
	if err != nil {
		return nil, err
	}
	if path != "" {
		return nil, fmt.Errorf("%s changed during generation", path)
	}
	return files, nil
}

func (c cli) staleQueries() (string, error) {
	cfg, err := c.readPackages()
	if err != nil {
		return "", err
	}
	if err := c.checkUnlisted(cfg); err != nil {
		return "", err
	}
	for _, p := range cfg.Records {
		path, file, err := c.readQueries(p.Output)
		if err != nil {
			return "", err
		}
		generated, err := os.ReadFile(c.path(p.Output))
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		current, err := file.Current(generated)
		if err != nil {
			return "", fmt.Errorf("check %s: %w", path, err)
		}
		if current {
			continue
		}
		return path, nil
	}
	return "", nil
}
