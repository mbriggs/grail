package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mbriggs/grail/recordgen"
)

func (c cli) readQueries(output string) (string, []byte, error) {
	path := filepath.Join(filepath.Dir(output), "queries.sql")
	data, err := os.ReadFile(c.path(path))
	if os.IsNotExist(err) {
		return path, nil, nil
	}
	return path, data, err
}

// Refresh once before building either process. Unchanged SQL needs no database.
func (c cli) refreshQueries(ctx context.Context) error {
	if env := c.getenv("GRAIL_ENV"); env != "" && env != "development" {
		return nil
	}
	cfg, err := c.readPackages()
	if err != nil {
		return err
	}
	for _, p := range cfg.Records {
		path, src, err := c.readQueries(p.Output)
		if err != nil {
			return err
		}
		generated, err := os.ReadFile(c.path(p.Output))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if recordgen.QueriesCurrent(generated, src) {
			continue
		}
		if err := c.command(ctx, []string{"db:generate"}); err != nil {
			return fmt.Errorf("refresh %s: %w", path, err)
		}
		return nil
	}
	return nil
}
