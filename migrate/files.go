// Package migrate runs versioned SQL migrations from directories or embedded files.
package migrate

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Version identifies a migration. Zero represents an empty database.
type Version int64

const timestampLayout = "20060102150405"

const partPattern = `[a-z0-9_]+`

var migrationPart = regexp.MustCompile("^" + partPattern + "$")
var filename = regexp.MustCompile(`^([0-9]+)_(` + partPattern + `)(?:\.(` + partPattern + `))?\.sql$`)

// ParseVersion accepts a filename or an integer with optional digit separators.
func ParseVersion(s string) (Version, error) {
	if parts := filename.FindStringSubmatch(path.Base(s)); parts != nil {
		s = parts[1]
	}
	if !digits.MatchString(s) {
		return 0, fmt.Errorf("invalid migration version %q", s)
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(s, "_", ""), 10, 64)
	return Version(n), err
}

var digits = regexp.MustCompile(`^[0-9]+(_[0-9]+)*$`)

// Status includes applied versions with missing files (empty Path).
type Status struct {
	source            fs.FS
	Path, Name, Scope string
	Version           Version
	Applied           bool
}

// Versions name whole UTC seconds. Discovery and generation both
// exclude the second exactly one day ahead.
func timestampLimit() time.Time {
	return time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
}

func discover(roots []fs.FS) ([]Status, error) {
	var files []Status
	versions := map[Version]string{}
	names := map[string]string{}
	limit := timestampLimit().Format(timestampLayout)
	for _, root := range roots {
		err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".sql") {
				return nil
			}
			parts := filename.FindStringSubmatch(d.Name())
			if parts == nil {
				return fmt.Errorf("invalid migration filename %s", p)
			}
			v, err := ParseVersion(parts[1])
			if err != nil || v == 0 || len(parts[1]) > 14 || len(parts[1]) == 14 && parts[1] >= limit {
				return fmt.Errorf("invalid or future version in %s", p)
			}
			if len(parts[1]) == 14 {
				if _, err := time.Parse(timestampLayout, parts[1]); err != nil {
					return fmt.Errorf("invalid timestamp in %s: %w", p, err)
				}
			}
			if prev := versions[v]; prev != "" {
				return fmt.Errorf("duplicate version %d in %s and %s", v, prev, p)
			}
			if prev := names[parts[2]]; prev != "" {
				return fmt.Errorf("duplicate name in %s and %s", prev, p)
			}
			names[parts[2]] = p
			versions[v] = p
			files = append(files, Status{Version: v, Path: p, Name: parts[2], Scope: parts[3], source: root})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(files, byVersion)
	return files, nil
}
func byVersion(a, b Status) int { return cmp.Compare(a.Version, b.Version) }

const separator = "---- create above / drop below ----"
const disableTx = "---- tern: disable-tx ----"

var ErrIrreversible = errors.New("irreversible migration")

type script struct {
	sql       string
	line      int // Where sql starts in the file.
	outsideTx bool
	rebuild   bool
}

func readScript(file Status, down bool) (script, error) {
	data, err := fs.ReadFile(file.source, file.Path)
	if err != nil {
		return script{}, err
	}
	var s script
	var body strings.Builder
	below, number := false, 0
	for line := range strings.SplitSeq(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		number++
		if strings.TrimSpace(line) == separator {
			if below {
				return script{}, errors.New("multiple migration separators")
			}
			below = true
			continue
		}
		if below != down {
			continue
		}
		if s.line == 0 && strings.TrimSpace(line) != "" {
			s.line = number
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	s.sql = strings.TrimSpace(body.String())
	if strings.Trim(s.readHeader(), "; \t\n\r") == "" {
		if down {
			return s, ErrIrreversible
		}
		return s, errors.New("empty up migration")
	}
	return s, nil
}

// Only leading comments can set the execution mode. Keep them in the SQL
// so Copy and Revert preserve the original directives and line numbers.
func (s *script) readHeader() string {
	rest := s.sql
	ambiguous := false
	for rest != "" {
		token := sqliteToken.FindString(rest)
		if !sqliteTrivia(token) {
			break
		}
		// PostgreSQL nests block comments and SQLite ends them at the
		// first closing delimiter. Never opt out of a transaction beyond
		// a comment that the engines could interpret differently.
		if strings.HasPrefix(token, "/*") && strings.Contains(token[2:], "/*") {
			ambiguous = true
		}
		switch strings.TrimSpace(token) {
		case disableTx:
			if !ambiguous {
				s.outsideTx = true
			}
		case "---- grail: sqlite-rebuild ----":
			s.rebuild = true
		}
		rest = rest[len(token):]
	}
	return rest
}
