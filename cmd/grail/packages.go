package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/mbriggs/grail/recordgen"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type recordPackage struct {
	Through []recordgen.Through `json:"through"`
	Package string              `json:"package"`
	Output  string              `json:"output"`
	Tables  []string            `json:"tables"`
}

type packages struct {
	Records []recordPackage `json:"records"`
	owners  map[string]int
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
	dirs := map[string]bool{"web": true, ".": true}
	for i, r := range p.Records {
		dir := filepath.Dir(r.Output)
		if !token.IsIdentifier(r.Package) || r.Package == "_" || r.Package == "main" {
			return p, fmt.Errorf("invalid records package %q", r.Package)
		}
		if !filepath.IsLocal(r.Output) || filepath.Clean(r.Output) != r.Output || !strings.HasSuffix(r.Output, ".gen.go") || dirs[dir] || strings.HasPrefix(filepath.Base(r.Output), ".") || strings.HasPrefix(filepath.Base(r.Output), "_") {
			return p, fmt.Errorf("invalid or conflicting records output %q", r.Output)
		}
		dirs[dir] = true
		if r.Tables == nil {
			if _, ok := p.owners[""]; ok {
				return p, fmt.Errorf("only one records package may omit tables")
			}
			p.owners[""] = i
		} else if len(r.Tables) == 0 {
			return p, fmt.Errorf("empty tables list for %s", r.Package)
		}
		for _, table := range r.Tables {
			if _, ok := p.owners[table]; ok || table == "" {
				return p, fmt.Errorf("invalid or duplicate table %q", table)
			}
			p.owners[table] = i
		}
	}
	return p, nil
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
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return p, fmt.Errorf("grail.json: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return p, fmt.Errorf("unexpected content after grail.json configuration")
	}
	return p, nil
}

func (p packages) owner(table string) (int, error) {
	if i, ok := p.owners[table]; ok {
		return i, nil
	}
	if i, ok := p.owners[""]; ok {
		return i, nil
	}
	return 0, fmt.Errorf("assign table %q to a records package in grail.json", table)
}
