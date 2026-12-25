// Package queryfiles finds a records package's SQL, for the generator and the linter.
package queryfiles

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// File is one SQL file. Name has no directory.
type File struct{ Name, Text string }

// Default holds a package's queries until they are split by topic.
const Default = "queries.sql"

// Is reports whether a file holds queries. Other SQL, such as a fixture, needs no suffix.
func Is(name string) bool { return name == Default || strings.HasSuffix(name, "."+Default) }

// Read returns a directory's query files by name. A missing directory has none.
func Read(dir string) ([]File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var files []File
	for _, entry := range entries {
		if entry.IsDir() || !Is(entry.Name()) {
			continue
		}
		text, err := os.ReadFile(filepath.Join(dir, entry.Name())) //nolint:gosec // The caller names the package.
		if err != nil {
			return nil, err
		}
		files = append(files, File{entry.Name(), string(text)})
	}
	return files, nil
}

// Digest identifies what the files hold. It is empty if they hold nothing. A package
// with only queries.sql keeps the digest it had before other files were read.
func Digest(files []File) string {
	// The generator lists queries.sql first and a directory lists it by name.
	files = slices.SortedFunc(slices.Values(files), func(a, b File) int {
		if (a.Name == Default) != (b.Name == Default) {
			if a.Name == Default {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	hash := sha256.New()
	empty := true
	for _, file := range files {
		if file.Text == "" {
			continue
		}
		empty = false
		if len(files) > 1 || file.Name != Default {
			hash.Write(fmt.Appendf(nil, "%s %d\n", file.Name, len(file.Text)))
		}
		hash.Write([]byte(file.Text))
	}
	if empty {
		return ""
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}
