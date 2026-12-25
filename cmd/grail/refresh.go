package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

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
	if err := c.command(ctx, []string{"db:generate"}); err != nil {
		return fmt.Errorf("refresh %s: %w", path, err)
	}
	return nil
}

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
