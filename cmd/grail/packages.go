package main

import (
	"encoding/json/v2"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/mbriggs/grail/recordgen"
)

type recordPackage struct {
	Associations *bool               `json:"associations"`
	Package      string              `json:"package"`
	Output       string              `json:"output"`
	Through      []recordgen.Through `json:"through"`
	Tables       []string            `json:"tables"`
	Compact      bool                `json:"compact,omitempty"`
}

const sqlOnlyOwner = -1

type packages struct {
	owners  map[string]int
	SQLOnly []string        `json:"sql_only,omitempty"`
	Records []recordPackage `json:"records"`
}

// A single unfiltered package can own any tables that aren't listed explicitly.
func (c cli) readPackages() (packages, error) {
	p, err := c.loadPackages()
	if err != nil {
		return p, err
	}
	if len(p.Records) == 0 {
		return p, fmt.Errorf("grail.json needs at least one records package")
	}
	p.owners = make(map[string]int)
	for _, table := range p.SQLOnly {
		if _, dup := p.owners[table]; dup || table == "" {
			return p, fmt.Errorf("invalid or duplicate sql_only table %q", table)
		}
		p.owners[table] = sqlOnlyOwner
	}
	dirs := map[string]bool{"web": true, ".": true}
	for i, r := range p.Records {
		if err := r.claimDirectory(dirs); err != nil {
			return p, err
		}
		if claimErr := r.claimTables(p.owners, i); claimErr != nil {
			return p, claimErr
		}
	}
	return p, nil
}

// Keep edits to compact input models out of the generated package so the
// Go build cache can reuse records and checked queries.
func (p packages) inputDirectory(target recordPackage) (string, error) {
	dir := filepath.Dir(target.Output)
	if !target.Compact {
		return dir, nil
	}
	dir = filepath.Join(dir, "inputs")
	for _, other := range p.Records {
		if filepath.Dir(other.Output) == dir {
			return "", fmt.Errorf("compact scaffold needs %s for inputs, but it contains %s", dir, other.Output)
		}
	}
	return dir, nil
}

func (r recordPackage) claimTables(owners map[string]int, i int) error {
	if r.Compact && (r.Associations != nil && *r.Associations || len(r.Through) != 0) {
		return fmt.Errorf("compact package %s cannot generate associations or through paths", r.Package)
	}
	if r.Tables == nil {
		if _, ok := owners[""]; ok {
			return fmt.Errorf("only one records package may omit tables")
		}
		owners[""] = i
	} else if len(r.Tables) == 0 && (r.Compact || len(r.Through) != 0 || r.Associations != nil) {
		return fmt.Errorf("query-only package %s cannot declare associations or compact records", r.Package)
	}
	for _, table := range r.Tables {
		if _, ok := owners[table]; ok || table == "" {
			return fmt.Errorf("invalid or duplicate table %q", table)
		}
		owners[table] = i
	}
	return nil
}

func (c cli) loadPackages() (packages, error) {
	var p packages
	data, err := os.ReadFile(c.path("grail.json"))
	if os.IsNotExist(err) {
		p.Records = []recordPackage{{Package: "domain", Output: "domain/records.gen.go"}}
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p, json.RejectUnknownMembers(true)); err != nil {
		return p, fmt.Errorf("grail.json: %w", err)
	}
	return p, nil
}

func (p packages) owner(table string) (int, error) {
	if i, ok := p.owners[table]; ok {
		if i == sqlOnlyOwner {
			return 0, fmt.Errorf("table %q is listed in sql_only and has no generated record", table)
		}
		return i, nil
	}
	if i, ok := p.owners[""]; ok {
		return i, nil
	}
	return 0, fmt.Errorf("assign table %q to a records package in grail.json", table)
}

func (r recordPackage) queriesOnly() bool { return r.Tables != nil && len(r.Tables) == 0 }

func (r recordPackage) claimDirectory(dirs map[string]bool) error {
	dir := filepath.Dir(r.Output)
	if !token.IsIdentifier(r.Package) || r.Package == "_" || r.Package == "main" && !r.queriesOnly() {
		return fmt.Errorf("invalid records package %q", r.Package)
	}
	if !filepath.IsLocal(r.Output) || filepath.Clean(r.Output) != r.Output || !strings.HasSuffix(r.Output, ".gen.go") || dirs[dir] || strings.HasPrefix(filepath.Base(r.Output), ".") || strings.HasPrefix(filepath.Base(r.Output), "_") {
		return fmt.Errorf("invalid or conflicting records output %q", r.Output)
	}
	dirs[dir] = true
	return nil
}
