package migrate

import (
	"bytes"
	"errors"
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
	if !migrationPart.MatchString(name) {
		return "", fmt.Errorf("invalid migration name %q", name)
	}
	existing, next, err := destination(dir)
	if err != nil {
		return "", err
	}
	if f, ok := existing[name]; ok {
		return "", fmt.Errorf("%s already exists", f.Path)
	}
	if !next.Before(timestampLimit()) {
		return "", fmt.Errorf("next timestamp too far in future")
	}
	return writeFile(dir, next, name, []byte(up+"\n\n"+separator+"\n\n"+down+"\n"))
}

// Copy imports a package's migrations once, preserving their original SQL.
// Check the entire package for name conflicts before creating any files.
func Copy(dir, scope string, source fs.FS) ([]string, error) {
	if !migrationPart.MatchString(scope) {
		return nil, fmt.Errorf("invalid migration scope %q", scope)
	}
	files, err := discover([]fs.FS{source})
	if err != nil || len(files) == 0 {
		return nil, err
	}
	existing, next, err := destination(dir)
	if err != nil {
		return nil, err
	}
	pending := files[:0]
	for _, f := range files {
		local, ok := existing[f.Name]
		if !ok {
			pending = append(pending, f)
		} else if err := checkCopy(local, f, scope); err != nil {
			return nil, err
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}
	// Only new files consume timestamps. Check the last before writing the first.
	last := next.Add(time.Duration(len(pending)-1) * time.Second)
	if !last.Before(timestampLimit()) {
		return nil, fmt.Errorf("next timestamp too far in future")
	}
	var paths []string
	for _, f := range pending {
		data, err := fs.ReadFile(source, f.Path)
		if err != nil {
			return paths, err
		}
		body := append(fmt.Appendf(nil, "-- From %s (%d)\n", scope, f.Version), data...)
		p, err := writeFile(dir, next, f.Name+"."+scope, body)
		if err != nil {
			return paths, err
		}
		paths = append(paths, p)
		next = next.Add(time.Second)
	}
	return paths, nil
}

// Scoped copies belong to the application. Adopt pre-install unscoped
// migrations only if the original SQL matches byte for byte.
func checkCopy(local, incoming Status, scope string) error {
	if local.Scope == scope {
		return nil
	}
	if local.Scope != "" {
		return fmt.Errorf("%s already exists", local.Path)
	}
	original, err := fs.ReadFile(local.source, local.Path)
	if err != nil {
		return err
	}
	data, err := fs.ReadFile(incoming.source, incoming.Path)
	if err != nil {
		return err
	}
	if !bytes.Equal(original, data) {
		return fmt.Errorf("%s already exists", local.Path)
	}
	return nil
}

func destination(dir string) (map[string]Status, time.Time, error) {
	var next time.Time
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, next, err
	}
	files, err := discover([]fs.FS{os.DirFS(dir)})
	if err != nil {
		return nil, next, err
	}
	names := make(map[string]Status, len(files))
	for _, f := range files {
		names[f.Name] = f
	}
	next = time.Now().UTC().Truncate(time.Second)
	if len(files) > 0 && files[len(files)-1].Version >= 10000000000000 {
		stamp, err := time.Parse(timestampLayout, fmt.Sprint(files[len(files)-1].Version))
		if err != nil {
			return nil, next, err
		}
		if !stamp.Before(next) {
			next = stamp.Add(time.Second)
		}
	}
	return names, next, nil
}

func writeFile(dir string, next time.Time, suffix string, data []byte) (string, error) {
	p := filepath.Join(dir, next.Format(timestampLayout)+"_"+suffix+".sql")
	file, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", errors.Join(err, os.Remove(p))
	}
	return p, nil
}

// Revert writes an inverse migration without editing previously applied SQL.
// Each distinct version is reversed once, newest first. Revert nontransactional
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
	multiple := len(wanted) > 1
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
			if multiple && s.rebuild {
				return "", fmt.Errorf("revert %s separately: SQLite rebuild", f.Path)
			}
			if multiple && s.outsideTx {
				return "", fmt.Errorf("revert %s separately: transaction disabled", f.Path)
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
