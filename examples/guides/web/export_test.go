package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web/webtest"
)

func TestExportMatchesPublishedSite(t *testing.T) {
	t.Setenv("GRAIL_RELOAD_VIEWS", "0")
	site, err := Routes()
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, site, origin)
	dir := filepath.Join(t.TempDir(), "public")
	if err = Export(dir); err != nil {
		t.Fatal(err)
	}
	check := func(path, name string) []byte {
		t.Helper()
		got, readErr := fs.ReadFile(os.DirFS(dir), strings.TrimPrefix(name, "/"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !bytes.Equal(got, client.Get(path, 200).Body.Bytes()) {
			t.Errorf("export differs for %s", path)
		}
		return got
	}
	var sitemap struct {
		URLs []string `xml:"url>loc"`
	}
	if err = xml.Unmarshal(check("/sitemap.xml", "sitemap.xml"), &sitemap); err != nil {
		t.Fatal(err)
	}
	check("/search.json", "search.json")
	for _, loc := range sitemap.URLs {
		path := strings.TrimPrefix(loc, origin)
		check(path, filepath.Join(path, "index.html"))
	}
	check("/assets/search.js", "assets/search.js")
	css, err := source.ReadFile("assets/site.css")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(css)
	path := fmt.Sprintf("/assets/site-%x.css", digest[:12])
	check(path, path)
	if err = Export(dir); err == nil {
		t.Fatal("reusing an export directory could publish stale files")
	}
}
