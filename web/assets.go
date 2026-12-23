package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Assets serves a snapshot of public files. Mount it on GET /assets/{name...}
// outside session middleware. Logical names revalidate on each use and
// fingerprinted names can be cached for a year.
type Assets struct {
	files   map[string]*asset
	version string
}

// Version identifies the names and contents of all files in the snapshot.
// Use it to invalidate long-lived pages when an imported module changes.
func (a *Assets) Version() string { return a.version }

type asset struct {
	compressedTag           string
	media, tag, fingerprint string
	body, compressed        []byte
}

// Reserve these names across deployments, including after a file is removed.
var fingerprinted = regexp.MustCompile(`-[a-f0-9]{64}(\.[^.]*)?$`)

// LoadAssets reads the regular files in dir and its subdirectories. Supply a
// trusted directory containing only public assets. Names starting with a dot are
// skipped. A route on /assets/{name} serves just the files directly in dir.
func LoadAssets(source fs.FS, dir string) (*Assets, error) {
	source, err := fs.Sub(source, dir)
	if err != nil {
		return nil, err
	}
	names, err := assetNames(source)
	if err != nil {
		return nil, err
	}
	a := &Assets{files: make(map[string]*asset, 2*len(names))}
	manifest := sha256.New()
	var compressor assetCompressor
	for _, name := range names {
		if fingerprinted.MatchString(name) {
			return nil, fmt.Errorf("web: reserved fingerprinted asset name %q", name)
		}
		body, err := fs.ReadFile(source, name)
		if err != nil {
			return nil, err
		}
		ext := path.Ext(name)
		digest := fmt.Sprintf("%x", sha256.Sum256(body))
		version := strings.TrimSuffix(name, ext) + "-" + digest + ext
		// Names arrive in a fixed order. Quote each fingerprint to delimit unusual names.
		if _, writeErr := fmt.Fprintf(manifest, "%q\n", version); writeErr != nil {
			return nil, writeErr
		}
		media := mime.TypeByExtension(ext)
		if media == "" {
			media = "application/octet-stream"
		}
		file := &asset{body: body, media: media, tag: `"` + digest + `"`, fingerprint: version}
		if compressed := compressor.encode(media, body); compressed != nil {
			file.compressed = compressed
			file.compressedTag = fmt.Sprintf(`"%x"`, sha256.Sum256(compressed))
		}
		a.files[name], a.files[version] = file, file
	}
	a.version = fmt.Sprintf("%x", manifest.Sum(nil))
	return a, nil
}

func assetNames(source fs.FS) ([]string, error) {
	var names []string
	err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case name != "." && strings.HasPrefix(entry.Name(), "."):
			if entry.IsDir() {
				return fs.SkipDir
			}
		case entry.Type().IsRegular():
			names = append(names, name)
		}
		return nil
	})
	return names, err
}

// Path resolves a logical filename, such as app.css or controllers/menu.js,
// to a content-addressed URL path.
func (a *Assets) Path(name string) (string, error) {
	file := a.files[name]
	if file == nil || name == file.fingerprint {
		return "", fmt.Errorf("web: unknown asset %q", name)
	}
	return file.url(), nil
}

func (f *asset) url() string { return assetURL(f.fingerprint) }

func assetURL(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/assets/" + strings.Join(parts, "/")
}

func (a *Assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, "/assets/")
	file := a.files[name]
	if !ok || file == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	data, tag := file.body, file.tag
	if file.compressed != nil {
		vary(w.Header(), "Accept-Encoding")
		switch assetEncoding(r.Header.Values("Accept-Encoding")) {
		case "gzip":
			data, tag = file.compressed, file.compressedTag
			w = gzipAssetWriter{w, len(data)}
			// Serve the complete encoded file. A multipart range wrapper is not gzip.
			if r.Header.Get("Range") != "" {
				r = r.Clone(r.Context())
				r.Header.Del("Range")
			}
		case "":
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
	}
	body := bytes.NewReader(data)
	public := !setsCookie(w.Header())
	if name != file.fingerprint || !public {
		serveRepresentation(w, r, file.media, tag, time.Time{}, public, body)
		return
	}
	w.Header().Set("Content-Type", file.media)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", tag)
	http.ServeContent(w, r, "", time.Time{}, body)
}

// Set the encoding only after ServeContent accepts the preconditions.
// A 412 has no compressed body and a 304 carries only the validator.
type gzipAssetWriter struct {
	http.ResponseWriter
	size int
}

func (w gzipAssetWriter) WriteHeader(status int) {
	if status == http.StatusOK {
		w.Header().Del("Accept-Ranges")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(w.size))
	}
	w.ResponseWriter.WriteHeader(status)
}

// Reuse the encoder and scratch space only during snapshot construction.
type assetCompressor struct {
	writer *gzip.Writer
	buf    bytes.Buffer
}

func (c *assetCompressor) encode(media string, body []byte) []byte {
	kind, _, _ := strings.Cut(media, ";")
	if len(body) < 1024 || !(strings.HasPrefix(kind, "text/") || kind == "application/javascript" || kind == "image/svg+xml") {
		return nil
	}
	c.buf.Reset()
	if c.writer == nil {
		c.writer, _ = gzip.NewWriterLevel(&c.buf, gzip.BestSpeed)
	} else {
		c.writer.Reset(&c.buf)
	}
	// bytes.Buffer writes cannot fail.
	_, _ = c.writer.Write(body)
	_ = c.writer.Close()
	if c.buf.Len() >= len(body) {
		return nil
	}
	return bytes.Clone(c.buf.Bytes())
}

// An explicit coding overrides the wildcard. Identity remains a fallback
// unless the client excludes it or gives it an explicit preference.
func assetEncoding(lines []string) string {
	gz, identity, star := -1, -1, -1
	for _, line := range lines {
		for item := range strings.SplitSeq(line, ",") {
			name, q := parseRange(item)
			switch strings.ToLower(name) {
			case "gzip", "x-gzip":
				gz = max(gz, q)
			case "identity":
				identity = max(identity, q)
			case "*":
				star = max(star, q)
			}
		}
	}
	if gz < 0 {
		gz = star
	}
	if gz > 0 && gz >= identity {
		return "gzip"
	}
	if identity == 0 || identity < 0 && star == 0 {
		return ""
	}
	return "identity"
}
