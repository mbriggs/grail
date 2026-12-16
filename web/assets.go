package web

import (
	"bytes"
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

// Assets serves a snapshot of public files. Mount it on GET /assets/{name}
// outside session middleware. Logical names revalidate on each use and
// fingerprinted names can be cached for a year.
type Assets struct {
	files map[string]*asset
}

type asset struct {
	body                    []byte
	media, tag, fingerprint string
}

// Reserve these names across deployments, including after a file is removed.
var fingerprinted = regexp.MustCompile(`-[a-f0-9]{64}(\.[^.]*)?$`)

// LoadAssets reads the regular files directly in dir. Supply a trusted
// directory containing only public assets. Dotfiles and subdirectories are skipped.
func LoadAssets(source fs.FS, dir string) (*Assets, error) {
	entries, err := fs.ReadDir(source, dir)
	if err != nil {
		return nil, err
	}
	a := &Assets{files: make(map[string]*asset, 2*len(entries))}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || strings.HasPrefix(name, ".") {
			continue
		}
		if fingerprinted.MatchString(name) {
			return nil, fmt.Errorf("web: reserved fingerprinted asset name %q", name)
		}
		body, err := fs.ReadFile(source, path.Join(dir, name))
		if err != nil {
			return nil, err
		}
		ext := path.Ext(name)
		digest := fmt.Sprintf("%x", sha256.Sum256(body))
		version := strings.TrimSuffix(name, ext) + "-" + digest + ext
		media := mime.TypeByExtension(ext)
		if media == "" {
			media = "application/octet-stream"
		}
		file := &asset{body: body, media: media, tag: `"` + digest + `"`, fingerprint: version}
		a.files[name], a.files[version] = file, file
	}
	return a, nil
}

// Path resolves a logical filename to a content-addressed URL path.
func (a *Assets) Path(name string) (string, error) {
	file := a.files[name]
	if file == nil || name == file.fingerprint {
		return "", fmt.Errorf("web: unknown asset %q", name)
	}
	return "/assets/" + url.PathEscape(file.fingerprint), nil
}

func (a *Assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, "/assets/")
	file := a.files[name]
	if !ok || file == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	body := bytes.NewReader(file.body)
	public := !setsCookie(w.Header())
	if name != file.fingerprint || !public {
		serveRepresentation(w, r, file.media, file.tag, time.Time{}, public, body)
		return
	}
	w.Header().Set("Content-Type", file.media)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", file.tag)
	http.ServeContent(w, r, "", time.Time{}, body)
}
