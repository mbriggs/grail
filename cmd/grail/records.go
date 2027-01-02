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

	"github.com/mbriggs/grail/internal/querydescribe"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
	schemapg "github.com/mbriggs/grail/schema/pg"
	"github.com/mbriggs/grail/schema/sqlite"
)

func inspect(ctx context.Context, raw, namespace string) (tables []schema.Table, result error) {
	conn, err := connectDatabase(ctx, raw)
	if err != nil {
		return nil, err
	}
	defer closePostgres(ctx, conn, &result)
	return schemapg.Inspect(ctx, conn, namespace)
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

func (c cli) records(ctx context.Context, raw string, check bool) (result error) {
	conn, err := connectDatabase(ctx, raw)
	if err != nil {
		return err
	}
	defer closePostgres(ctx, conn, &result)
	tables, err := schemapg.Inspect(ctx, conn, "public")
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
	if err = c.checkUnlisted(cfg); err != nil {
		return err
	}
	groups, err := cfg.groupTables(engine, tables)
	if err != nil {
		return err
	}
	// Validate every destination and render every package before replacing any files.
	pending := make([][]byte, len(groups))
	for i, target := range cfg.Records {
		queryPath, queries, err := c.readQueries(target.Output)
		if err != nil {
			return err
		}
		if target.queriesOnly() && queries.Empty() {
			return fmt.Errorf("%s: empty tables list requires %s", target.Output, queryPath)
		}
		queries.Describe = describe
		data, err := engine.Generate(target.Package, groups[i], recordgen.Options{
			Queries:      queries,
			Through:      target.Through,
			Associations: target.Associations != nil && *target.Associations,
		})
		if err != nil {
			return fmt.Errorf("%s: %w", target.Output, err)
		}
		changed, err := c.checkRecordOutput(target.Output, data, check, queryPath, !queries.Empty())
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		pending[i] = data
	}
	return c.writeRecords(cfg, pending, groups)
}

func (c cli) writeRecords(cfg packages, pending [][]byte, groups [][]schema.Table) (err error) {
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &err)
	for i, data := range pending {
		if data == nil {
			continue
		}
		path := cfg.Records[i].Output
		if err = root.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		old, err := root.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err = replaceFile(root, path, data, 0644); err != nil {
			return err
		}
		// The generated record repeats the warning, so it's printed once.
		for _, table := range groups[i] {
			if warning := recordgen.CheckLockVersion(table); warning != nil && !strings.Contains(string(old), "// "+warning.Error()+"\n") {
				fmt.Fprintln(os.Stderr, "warning:", warning)
			}
		}
		for _, note := range recordgen.Renames(old, data) {
			fmt.Fprintf(os.Stderr, "%s: %s\n", path, note)
		}
	}
	return nil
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
	return checkSiblingNames(path, files, fset, generated.Name.Name, names)
}

func checkSiblingNames(path string, files []os.DirEntry, fset *token.FileSet, pkg string, names map[string]bool) error {
	dir := filepath.Dir(path)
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
		if f.Name.Name != pkg {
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

func (p packages) groupTables(engine recordgen.Target, tables []schema.Table) ([][]schema.Table, error) {
	groups := make([][]schema.Table, len(p.Records))
	for _, table := range tables {
		if p.owners[table.Name] == sqlOnlyOwner {
			continue
		}
		// SQLite shares main with application tables. Keep framework storage
		// visible to inspection and allow explicit opt-in via grail.json.
		if _, explicit := p.owners[table.Name]; engine == recordgen.SQLite && !explicit {
			switch table.Name {
			case "grail_mailbox_inbound_emails", "grail_jobs_deliveries", "grail_jobs_processes", "grail_jobs_batches", "grail_jobs_pending", "grail_jobs_pauses", "grail_jobs_clears", "grail_jobs_recurring_tasks", "grail_jobs_recurring_executions", "grail_jobs_task_successes", "grail_jobs_effects", "grail_jobs_rates", "grail_cache_entries", "grail_cache_counters", "grail_cable_messages", "grail_cable_topics", "grail_oauth_clients", "grail_oauth_client_secrets", "grail_oauth_connections", "grail_oauth_codes", "grail_oauth_tokens", "grail_mcp_requests":
				continue
			}
		}
		i, err := p.owner(table.Name)
		if err != nil {
			return nil, err
		}
		groups[i] = append(groups[i], table)
	}
	return groups, nil
}

func (c cli) checkRecordOutput(output string, data []byte, check bool, queryPath string, hasSQL bool) (bool, error) {
	outPath := c.path(output)
	if err := checkRecordNames(outPath, data); err != nil {
		return false, fmt.Errorf("%s: %w", output, err)
	}
	//nolint:gosec // The configured generation destination must be checked before replacement.
	old, err := os.ReadFile(outPath)
	if bytes.Equal(old, data) {
		return false, nil
	}
	if err == nil && !strings.HasPrefix(string(old), recordgen.Header) {
		return false, fmt.Errorf("refusing to overwrite %s", output)
	}
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if check {
		if hasSQL {
			return false, fmt.Errorf("%s is missing or stale for the schema and %s; run grail db:generate", output, queryPath)
		}
		return false, fmt.Errorf("%s is missing or stale; run grail db:generate", output)
	}
	return true, nil
}
