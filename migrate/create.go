package migrate

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Create writes a timestamped migration. An empty down section is irreversible.
func Create(dir, name, up, down string) (string, error) {
	return writeFile(dir, name, "", []byte(up+"\n\n"+separator+"\n\n"+down+"\n"))
}

// Copy imports a package's migrations once, preserving their original SQL.
func Copy(dir, scope string, source fs.FS) ([]string, error) {
	if scope == "" {
		return nil, fmt.Errorf("missing scope")
	}
	files, err := discover([]fs.FS{source})
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range files {
		data, err := fs.ReadFile(source, f.Path)
		if err != nil {
			return paths, err
		}
		body := append(fmt.Appendf(nil, "-- From %s (%d)\n", scope, f.Version), data...)
		p, err := writeFile(dir, f.Name, scope, body)
		if err != nil {
			return paths, err
		}
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

func writeFile(dir, name, scope string, data []byte) (string, error) {
	suffix := name
	if scope != "" {
		suffix += "." + scope
	}
	if m := filename.FindStringSubmatch("1_" + suffix + ".sql"); m == nil || m[2] != name || m[3] != scope {
		return "", fmt.Errorf("invalid migration name or scope %q", suffix)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	files, err := discover([]fs.FS{os.DirFS(dir)})
	if err != nil {
		return "", err
	}

	next := time.Now().UTC().Truncate(time.Second)
	for _, f := range files {
		if f.Name == name {
			return "", existingMigration(f, scope, data)
		}
		if f.Version < 10000000000000 {
			continue
		}
		stamp, err := time.Parse(timestampLayout, fmt.Sprint(f.Version))
		if err != nil {
			return "", err
		}
		if !stamp.Before(next) {
			next = stamp.Add(time.Second)
		}
	}
	if !next.Before(time.Now().UTC().Add(24 * time.Hour)) {
		return "", fmt.Errorf("next timestamp too far in future")
	}
	p := filepath.Join(dir, next.Format(timestampLayout)+"_"+suffix+".sql")
	file, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		os.Remove(p)
		return "", err
	}
	return p, closeErr
}

func existingMigration(f Status, scope string, data []byte) error {
	// Adopt an identical unscoped migration from before package installs.
	if scope != "" && f.Scope == "" {
		original, err := fs.ReadFile(f.source, f.Path)
		if err != nil {
			return err
		}
		_, body, ok := bytes.Cut(data, []byte("\n"))
		if ok && bytes.Equal(original, body) {
			return nil
		}
	}
	if scope != "" && scope == f.Scope {
		return nil
	}
	return fmt.Errorf("%s already exists", f.Path)
}

// Revert writes an inverse migration without editing previously applied SQL.
// Multiple versions are reversed newest first. Revert nontransactional
// scripts and SQLite rebuilds separately to preserve their execution modes.
func Revert(dir string, versions ...Version) (string, error) {
	if len(versions) == 0 {
		return "", fmt.Errorf("specify at least one version")
	}
	files, err := discover([]fs.FS{os.DirFS(dir)})
	if err != nil {
		return "", err
	}
	wanted := map[Version]bool{}
	for _, v := range versions {
		wanted[v] = true
	}
	var names, up, down []string
	for _, f := range files {
		if !wanted[f.Version] {
			continue
		}
		delete(wanted, f.Version)
		names = append(names, f.Name)
		for _, reverse := range []bool{true, false} {
			s, err := readScript(f, reverse)
			if err != nil {
				return "", fmt.Errorf("%s: %w", f.Path, err)
			}
			if len(versions) > 1 && s.rebuild() {
				return "", fmt.Errorf("revert %s separately: SQLite rebuild", f.Path)
			}
			if s.outsideTx {
				if len(versions) > 1 {
					return "", fmt.Errorf("revert %s separately: transaction disabled", f.Path)
				}
				s.sql = disableTx + "\n" + s.sql
			}
			if reverse {
				up = append(up, s.sql)
			} else {
				down = append(down, s.sql)
			}
		}
	}
	for v := range wanted {
		return "", fmt.Errorf("unknown migration version %d", v)
	}
	slices.Reverse(up)
	return Create(dir, "revert_"+strings.Join(names, "_and_"), strings.Join(up, "\n;\n"), strings.Join(down, "\n;\n"))
}
