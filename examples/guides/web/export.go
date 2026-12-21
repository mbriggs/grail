package web

import (
	"os"
	"path/filepath"
	"strings"
)

// Export writes a fresh Pages artifact using the embedded production content.
func Export(dir string) error {
	site, err := render(source)
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0o750); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile("search.json", site.search, 0o600); err != nil {
		return err
	}
	if err := root.WriteFile("sitemap.xml", site.sitemap, 0o600); err != nil {
		return err
	}
	for path, body := range site.pages {
		name := filepath.Join(strings.TrimPrefix(path, "/"), "index.html")
		if err := root.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			return err
		}
		if err := root.WriteFile(name, body, 0o600); err != nil {
			return err
		}
	}
	return site.exportAssets(root)
}

func (s *renderedSite) exportAssets(root *os.Root) error {
	if err := root.Mkdir("assets", 0o750); err != nil {
		return err
	}
	entries, err := source.ReadDir("assets")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		// HTML uses fingerprints. Module imports use the original names.
		path, err := s.assets.Path(entry.Name())
		if err != nil {
			return err
		}
		name := "assets/" + entry.Name()
		data, err := source.ReadFile(name)
		if err != nil {
			return err
		}
		if err := root.WriteFile(name, data, 0o600); err != nil {
			return err
		}
		if err := root.WriteFile(strings.TrimPrefix(path, "/"), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
