package web

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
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

// A page repeats each script's fingerprint, and gzip can't shrink one. 96 bits are plenty to
// tell the versions of a file apart. Bundlers often end a file's name
// in 16 or 20 digits, which stays allowed.
const fingerprintDigits = 24

// Reserve these names across deployments, including after a file is removed. Fingerprints
// had all 64 digits before.
var fingerprinted = regexp.MustCompile(`-([a-f0-9]{24}|[a-f0-9]{64})(\.[^.]*)?$`)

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
	a := &Assets{files: make(map[string]*asset, 3*len(names))}
	manifest := sha256.New()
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
		version := strings.TrimSuffix(name, ext) + "-" + digest[:fingerprintDigits] + ext
		// Names arrive in a fixed order. Quote each fingerprint to delimit unusual names.
		if _, writeErr := fmt.Fprintf(manifest, "%q\n", version); writeErr != nil {
			return nil, writeErr
		}
		media := assetType(ext, mime.TypeByExtension)
		file := &asset{body: body, media: media, tag: `"` + digest + `"`, fingerprint: version}
		if compressed := compressAsset(media, body); compressed != nil {
			file.compressed = compressed
			file.compressedTag = fmt.Sprintf(`"%x"`, sha256.Sum256(compressed))
		}
		a.files[name], a.files[version] = file, file
		// A page from before an upgrade of Grail still asks for the long name.
		a.files[strings.TrimSuffix(name, ext)+"-"+digest+ext] = file
	}
	a.version = fmt.Sprintf("%x", manifest.Sum(nil))
	return a, nil
}

// assetType knows the files that Go doesn't. The machine's own table may lack them, as in
// a small container, or give an older name.
func assetType(ext string, lookup func(string) string) string {
	switch strings.ToLower(ext) {
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".webmanifest":
		return "application/manifest+json"
	}
	return cmp.Or(lookup(ext), "application/octet-stream")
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
	if file == nil || fingerprinted.MatchString(name) {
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
		switch acceptedEncoding(r.Header.Values("Accept-Encoding")) {
		case "gzip":
			data, tag = file.compressed, file.compressedTag
			w, r = gzipped(w, r)
		case "":
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
	}
	body := bytes.NewReader(data)
	public := !setsCookie(w.Header())
	if !fingerprinted.MatchString(name) || !public {
		serveRepresentation(w, r, file.media, tag, time.Time{}, public, body)
		return
	}
	w.Header().Set("Content-Type", file.media)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", tag)
	http.ServeContent(w, r, "", time.Time{}, body)
}
