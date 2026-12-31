// Package imports reads Campfire's Slack and Discord exports in place.
package imports

import (
	"archive/zip"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"
)

const (
	maxFileSize = 16 << 20
	headSize    = 64 << 10
)

var (
	ErrUnreadable = errors.New("unreadable export")
	ErrTooLarge   = errors.New("export entry too large")
)

type entry struct {
	open func() (io.ReadCloser, error)
	size uint64
}

type archive map[string]entry

// The caller owns the upload. No entry name ever reaches the filesystem.
func openArchive(src io.ReaderAt, size int64) (archive, error) {
	var magic [4]byte
	if size < 4 {
		return nil, ErrUnreadable
	}
	if _, err := src.ReadAt(magic[:], 0); err != nil {
		return nil, err
	}
	if string(magic[:]) != "PK\x03\x04" {
		return archive{"export.json": {size: uint64(size), open: func() (io.ReadCloser, error) {
			return io.NopCloser(io.NewSectionReader(src, 0, size)), nil
		}}}, nil
	}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return nil, fmt.Errorf("%w: damaged zip", ErrUnreadable)
	}
	files := archive{}
	for _, f := range z.File {
		if !f.Mode().IsRegular() || hidden(f.Name) {
			continue
		}
		if _, exists := files[f.Name]; exists || !fs.ValidPath(f.Name) || strings.ContainsAny(f.Name, "\\\x00") {
			return nil, ErrUnreadable
		}
		files[f.Name] = entry{size: f.UncompressedSize64, open: f.Open}
	}
	return unwrapFolder(files), nil
}

func hidden(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return strings.HasPrefix(name, "__MACOSX/")
}

// Finder wraps a re-zipped export in one extra directory.
func unwrapFolder(files archive) archive {
	prefix := ""
	for name := range files {
		folder, _, nested := strings.Cut(name, "/")
		if !nested || prefix != "" && prefix != folder+"/" {
			return files
		}
		prefix = folder + "/"
	}
	flat := archive{}
	for name, f := range files {
		flat[strings.TrimPrefix(name, prefix)] = f
	}
	return flat
}

func (a archive) paths() []string {
	var names []string
	for name := range a {
		if strings.EqualFold(path.Ext(name), ".json") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (e entry) read(limit int64, preview bool) ([]byte, error) {
	if e.open == nil {
		return nil, ErrUnreadable
	}
	if limit < 0 || limit > maxFileSize {
		return nil, ErrTooLarge
	}
	if !preview {
		if e.size > uint64(limit) {
			return nil, ErrTooLarge
		}
		limit++ // Check the actual stream even when the directory understates its size.
	}
	r, err := e.open()
	if err != nil {
		return nil, ErrUnreadable
	}
	b, err := io.ReadAll(io.LimitReader(r, limit))
	if closeErr := r.Close(); err != nil || closeErr != nil {
		return nil, ErrUnreadable
	}
	if !preview && int64(len(b)) == limit {
		return nil, ErrTooLarge
	}
	return b, nil
}

// checkSize refuses a file that decode would only refuse after other rooms are saved.
func (a archive) checkSize(name string) error {
	if a[name].size > maxFileSize {
		return fmt.Errorf("%s: %w", name, ErrTooLarge)
	}
	return nil
}

func (a archive) decode(name string, dest any) error {
	b, err := a[name].read(maxFileSize, false)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	// Slack and Discord export a mix of snake_case and camelCase field names.
	if json.Unmarshal(b, dest, json.MatchCaseInsensitiveNames(true)) != nil {
		return fmt.Errorf("%s: %w", name, ErrUnreadable)
	}
	return nil
}

// openAsset opens a bundled Discord file. DiscordChatExporter can write Windows separators.
func (p Plan) openAsset(channel, ref string, limit int64) (io.ReadCloser, error) {
	name, err := url.PathUnescape(ref)
	name = strings.ReplaceAll(name, "\\", "/")
	if err != nil || !fs.ValidPath(name) || limit < 0 {
		return nil, fs.ErrNotExist
	}
	f, ok := p.files[path.Join(path.Dir(channel), name)]
	if !ok {
		return nil, fs.ErrNotExist
	}
	if f.size > uint64(limit) {
		return nil, ErrTooLarge
	}
	return f.open()
}
