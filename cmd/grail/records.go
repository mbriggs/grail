package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/querydescribe"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
	"github.com/mbriggs/grail/schema/sqlite"
)

func inspect(ctx context.Context, raw, namespace string) ([]schema.Table, error) {
	conn, err := pgx.Connect(ctx, raw)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())
	return schema.Inspect(ctx, conn, namespace)
}

func printSchema(ctx context.Context, raw, namespace string) error {
	tables, err := inspect(ctx, raw, namespace)
	if err != nil {
		return err
	}
	return outputSchema(tables)
}

func outputSchema(tables []schema.Table) error {
	enc := jsontext.NewEncoder(os.Stdout, jsontext.WithIndent("  "))
	return json.MarshalEncode(enc, tables)
}

func (c cli) records(ctx context.Context, raw string, check bool) error {
	conn, err := pgx.Connect(ctx, raw)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	tables, err := schema.Inspect(ctx, conn, "public")
	if err != nil {
		return err
	}
	return c.generateRecords(recordgen.PostgreSQL, tables, check, func(q string) (recordgen.Description, error) { return querydescribe.Postgres(ctx, conn, q) })
}

func (c cli) sqliteRecords(ctx context.Context, path, op string, check bool) error {
	tables, err := sqlite.InspectFile(ctx, path)
	if err != nil {
		return err
	}
	if op == "db:inspect" {
		return outputSchema(tables)
	}
	return c.generateRecords(recordgen.SQLite, tables, check, func(q string) (recordgen.Description, error) { return querydescribe.SQLite(path, q) })
}

func (c cli) generateRecords(engine recordgen.Target, tables []schema.Table, check bool, describe func(string) (recordgen.Description, error)) error {
	cfg, err := c.readPackages()
	if err != nil {
		return err
	}
	groups := make([][]schema.Table, len(cfg.Records))
	for _, table := range tables {
		// SQLite shares main with application tables. Keep framework storage
		// visible to inspection and allow explicit opt-in via grail.json.
		if _, explicit := cfg.owners[table.Name]; engine == recordgen.SQLite && !explicit {
			switch table.Name {
			case "grail_mailbox_inbound_emails", "grail_jobs_deliveries", "grail_jobs_processes", "grail_jobs_batches", "grail_jobs_pending", "grail_jobs_pauses", "grail_jobs_clears", "grail_jobs_recurring_tasks", "grail_jobs_recurring_executions", "grail_cache_entries", "grail_cache_counters", "grail_cable_messages", "grail_cable_topics":
				continue
			}
		}
		i, err := cfg.owner(table.Name)
		if err != nil {
			return err
		}
		if err := recordgen.CheckLockVersion(table); err != nil {
			fmt.Fprintln(os.Stderr, "warning:", err)
		}
		groups[i] = append(groups[i], table)
	}
	// Validate every destination and render every package before replacing any files.
	pending := make([][]byte, len(groups))
	for i, target := range cfg.Records {
		queryPath := filepath.Join(filepath.Dir(target.Output), "queries.sql")
		sql, err := os.ReadFile(c.path(queryPath))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		data, err := engine.SourceWithQueries(target.Package, groups[i], recordgen.QueryFile{Text: string(sql), Describe: describe}, target.Through...)
		if err != nil {
			return fmt.Errorf("%s: %w", target.Output, err)
		}
		outPath := c.path(target.Output)
		if err := checkRecordNames(outPath, data); err != nil {
			return fmt.Errorf("%s: %w", target.Output, err)
		}
		old, err := os.ReadFile(outPath)
		if bytes.Equal(old, data) {
			continue
		}
		if err == nil && !strings.HasPrefix(string(old), recordgen.Header) {
			return fmt.Errorf("refusing to overwrite %s", target.Output)
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if check {
			if len(sql) > 0 {
				return fmt.Errorf("%s is missing or stale for the schema and %s; run grail db:generate", target.Output, queryPath)
			}
			return fmt.Errorf("%s is missing or stale; run grail db:generate", target.Output)
		}
		pending[i] = data
	}
	for i, data := range pending {
		if data == nil {
			continue
		}
		path := c.path(cfg.Records[i].Output)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := writeSource(path, data); err != nil {
			return err
		}
	}
	return nil
}

func writeSource(path string, data []byte) error {
	return replaceFile(path, data, 0644)
}

func replaceFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".grail-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Check the actual output, including helpers whose names depend on the
// schema. No type loading is needed while records are being regenerated.
func checkRecordNames(path string, data []byte) error {
	dir := filepath.Dir(path)
	files, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	generated, err := parser.ParseFile(fset, path, data, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	names := make(map[string]bool)
	for _, id := range packageNames(generated) {
		names[id.Name] = true
	}
	for _, entry := range files {
		name := entry.Name()
		if entry.IsDir() || name == filepath.Base(path) || !strings.HasSuffix(name, ".go") {
			continue
		}
		match, err := build.Default.MatchFile(dir, name)
		if err != nil {
			return err
		}
		if !match {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if f.Name.Name != generated.Name.Name {
			continue
		}
		for _, id := range packageNames(f) {
			if id.Name != "_" && names[id.Name] {
				return fmt.Errorf("generated name %s already declared at %s", id.Name, fset.PositionFor(id.Pos(), false))
			}
		}
	}
	return nil
}

func packageNames(f *ast.File) []*ast.Ident {
	var names []*ast.Ident
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				names = append(names, d.Name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					names = append(names, s.Name)
				case *ast.ValueSpec:
					names = append(names, s.Names...)
				}
			}
		}
	}
	return names
}
