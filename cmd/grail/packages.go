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
}

const sqlOnlyOwner = -1

type packages struct {
	owners  map[string]int
	SQLOnly []string `json:"sql_only,omitempty"`
	// SchemaDump is false for an application that doesn't keep db/schema.sql.
	SchemaDump *bool           `json:"schema_dump,omitempty"`
	Records    []recordPackage `json:"records"`
}

// A single unfiltered package can own any tables that aren't listed explicitly.
func (c cli) readPackages() (packages, error) {
	p, err := c.loadPackages()
	if err != nil {
		return p, err
	}
	err = p.claim()
	return p, err
}

func (c cli) loadPackages() (packages, error) {
	data, err := os.ReadFile(c.path(packagesPath))
	if os.IsNotExist(err) {
		return packages{Records: []recordPackage{{Package: "domain", Output: "domain/records.gen.go"}}}, nil
	}
	if err != nil {
		return packages{}, err
	}
	return decodePackages(data)
}

func decodePackages(data []byte) (packages, error) {
	var p packages
	if err := json.Unmarshal(data, &p, json.RejectUnknownMembers(true)); err != nil {
		return p, fmt.Errorf("grail.json: %w", err)
	}
	return p, nil
}

func (p *packages) claim() error {
	if len(p.Records) == 0 {
		return fmt.Errorf("grail.json needs at least one records package")
	}
	p.owners = make(map[string]int)
	for _, table := range p.SQLOnly {
		if _, dup := p.owners[table]; dup || table == "" {
			return fmt.Errorf("invalid or duplicate sql_only table %q", table)
		}
		p.owners[table] = sqlOnlyOwner
	}
	dirs := map[string]bool{"web": true, ".": true}
	for i, r := range p.Records {
		if err := r.claimDirectory(dirs); err != nil {
			return err
		}
		if claimErr := r.claimTables(p.owners, i); claimErr != nil {
			return claimErr
		}
	}
	return nil
}

func (r recordPackage) claimTables(owners map[string]int, i int) error {
	if r.Associations != nil && !*r.Associations && len(r.Through) != 0 {
		return fmt.Errorf("package %s requires associations for through paths", r.Package)
	}
	if r.Tables == nil {
		if _, ok := owners[""]; ok {
			return fmt.Errorf("only one records package may omit tables")
		}
		owners[""] = i
	} else if len(r.Tables) == 0 && (len(r.Through) != 0 || r.Associations != nil) {
		return fmt.Errorf("query-only package %s cannot declare associations", r.Package)
	}
	for _, table := range r.Tables {
		if _, ok := owners[table]; ok || table == "" {
			return fmt.Errorf("invalid or duplicate table %q", table)
		}
		owners[table] = i
	}
	return nil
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
	return 0, fmt.Errorf("table %q belongs to no package. List it in grail.json, or generate it with --in and the folder of its module", table)
}

func (r recordPackage) queriesOnly() bool { return r.Tables != nil && len(r.Tables) == 0 }

func (r recordPackage) claimDirectory(dirs map[string]bool) error {
	dir := filepath.Dir(r.Output)
	if !token.IsIdentifier(r.Package) || r.Package == "_" || r.Package == "main" && !r.queriesOnly() {
		return fmt.Errorf("invalid records package %q", r.Package)
	}
	if !filepath.IsLocal(r.Output) || filepath.Clean(r.Output) != filepath.FromSlash(r.Output) || !strings.HasSuffix(r.Output, ".gen.go") || dirs[dir] || strings.HasPrefix(filepath.Base(r.Output), ".") || strings.HasPrefix(filepath.Base(r.Output), "_") {
		return fmt.Errorf("invalid or conflicting records output %q", r.Output)
	}
	dirs[dir] = true
	return nil
}
