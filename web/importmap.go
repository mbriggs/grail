package web

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/mbriggs/grail/helper"
)

// Pins name the scripts that other scripts can import. A value is a file in
// the assets, an https URL, or a folder ending in a slash. A folder pins every
// script inside it, so "controllers": "controllers/" lets a script import
// "controllers/menu_controller". Its index.js also answers to the folder name.
type Pins map[string]string

// Importmap tells the browser where each imported name is. It belongs to one
// Assets snapshot and does not change afterward.
type Importmap struct {
	pins   map[string]string
	source string
}

// NewImportmap resolves every pin to its fingerprinted URL. It also maps the
// plain URL of each script, so a relative import such as "./menu.js" loads the
// same fingerprinted copy.
func NewImportmap(assets *Assets, pins Pins) (*Importmap, error) {
	if assets == nil {
		return nil, errors.New("web: load the assets before building an import map")
	}
	m := &Importmap{pins: map[string]string{}}
	for _, name := range slices.Sorted(maps.Keys(pins)) {
		if err := m.pin(assets, name, pins[name]); err != nil {
			return nil, err
		}
	}
	imports := maps.Clone(m.pins)
	for name, url := range assets.scripts() {
		imports[assetURL(name)] = url
	}
	// The page and its Content-Security-Policy need the same bytes. Escaping
	// also stops a file name from closing the script element.
	source, err := json.Marshal(map[string]any{"imports": imports}, json.Deterministic(true), jsontext.EscapeForHTML(true), jsontext.EscapeForJS(true))
	if err != nil {
		return nil, err
	}
	m.source = string(source)
	return m, nil
}

func (m *Importmap) pin(assets *Assets, name, target string) error {
	dir, folder := strings.CutSuffix(target, "/")
	switch {
	case name == "" || strings.HasPrefix(name, "/") || strings.HasPrefix(name, ".") || strings.HasSuffix(name, "/"):
		return fmt.Errorf("web: cannot pin %q: use a bare name such as \"menu\"", name)
	case strings.Contains(target, ":"):
		remote, err := url.Parse(target)
		if err != nil || remote.Scheme != "https" || remote.Hostname() == "" || folder {
			return fmt.Errorf("web: pin %q needs an asset or the https URL of one script, got %q", name, target)
		}
		return m.add(name, target)
	case !folder:
		location, err := assets.Path(target)
		if err != nil {
			return fmt.Errorf("web: pin %q: %w", name, err)
		}
		return m.add(name, location)
	}
	return m.pinFolder(assets, name, dir)
}

func (m *Importmap) pinFolder(assets *Assets, name, dir string) error {
	found := false
	for file, url := range assets.scripts() {
		inside, ok := strings.CutPrefix(file, dir+"/")
		if !ok {
			continue
		}
		found = true
		module := strings.TrimSuffix(inside, path.Ext(inside))
		if err := m.add(name+"/"+module, url); err != nil {
			return err
		}
		if module != "index" {
			continue
		}
		if err := m.add(name, url); err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("web: pin %q: no scripts in %s/", name, dir)
	}
	return nil
}

func (m *Importmap) add(name, url string) error {
	if old := m.pins[name]; old != "" && old != url {
		return fmt.Errorf("web: %q is pinned to both %s and %s", name, old, url)
	}
	m.pins[name] = url
	return nil
}

// scripts maps each logical script name to its fingerprinted URL.
func (a *Assets) scripts() map[string]string {
	urls := map[string]string{}
	for name, file := range a.files {
		if ext := path.Ext(name); name != file.fingerprint && (ext == ".js" || ext == ".mjs") {
			urls[name] = file.url()
		}
	}
	return urls
}

// hash admits the map in a Content-Security-Policy. It admits no script, since
// the bytes are not valid JavaScript.
func (m *Importmap) hash() string {
	sum := sha256.Sum256([]byte(m.source))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// tags writes the map, a preload for each pinned asset, then the entry script.
// Browsers ignore an import map that follows a module or preload.
func (m *Importmap) tags(entry string) (template.HTML, error) {
	src := m.pins[entry]
	if src == "" {
		return "", fmt.Errorf("web: nothing is pinned as %q", entry)
	}
	// #nosec G203 -- NewImportmap escaped the JSON for HTML.
	//grail:ignore raw-html-sink NewImportmap escaped the JSON for HTML
	out := template.HTML(`<script type="importmap">` + m.source + "</script>")
	urls := slices.Compact(slices.Sorted(maps.Values(m.pins)))
	for _, url := range urls {
		if url == src || !strings.HasPrefix(url, "/") {
			continue
		}
		link, err := helper.Element("link", "", helper.Attrs{}, "rel", "modulepreload", "href", url)
		if err != nil {
			return "", err
		}
		out += "\n" + link
	}
	// The policy keeps blocking inline scripts, so load the entry by URL.
	script, err := helper.ModuleScript(src)
	return out + "\n" + script, err
}

// ImportmapTags loads the page's scripts, starting with the one pinned as
// "application" unless another name is given. Put it in the head.
func (h RequestHelpers) ImportmapTags(entry ...string) (template.HTML, error) {
	m := h.controller.Importmap
	if m == nil {
		return "", errors.New("web: ImportmapTags needs an Importmap on the controller. Run grail generate javascript")
	}
	if len(entry) > 1 {
		return "", errors.New("web: ImportmapTags starts one script")
	}
	return m.tags(cmp.Or(append(entry, "application")...))
}
