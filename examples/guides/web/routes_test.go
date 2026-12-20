package web

import (
	"crypto/sha256"
	"encoding/json/v2"
	"encoding/xml"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
	"golang.org/x/net/html"
)

func TestPublishedPages(t *testing.T) {
	t.Setenv("GRAIL_RELOAD_VIEWS", "0")
	site, err := Routes()
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, site, origin)
	var sitemap struct {
		URLs []string `xml:"url>loc"`
	}
	const pagePolicy = "public, max-age=60"
	if err = xml.Unmarshal(publicGet(t, client, "/sitemap.xml", pagePolicy).Body.Bytes(), &sitemap); err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(source, "content/*.md")
	if err != nil {
		t.Fatal(err)
	}
	posts, err := fs.Glob(source, "content/blog/*.md")
	if err != nil || len(posts) == 0 || len(sitemap.URLs) != len(files)+len(posts)+5 {
		t.Fatalf("sitemap %v for chapters %v: %v", sitemap.URLs, files, err)
	}
	pages := map[string]map[string]bool{}
	var links []*url.URL
	references := map[string]*url.URL{}
	for _, loc := range sitemap.URLs {
		base, err := url.Parse(loc)
		if err != nil || !strings.HasPrefix(loc, origin+"/") || pages[base.Path] != nil {
			t.Fatalf("invalid sitemap entry %q", loc)
		}
		res := publicGet(t, client, base.Path, pagePolicy)
		if !strings.Contains(res.Body.String(), `rel="canonical" href="`+loc+`"`) {
			t.Errorf("canonical URL missing for %s", loc)
		}
		doc, err := html.Parse(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		pages[base.Path] = map[string]bool{}
		for n := range doc.Descendants() {
			for _, a := range n.Attr {
				switch a.Key {
				case "id":
					if pages[base.Path][a.Val] {
						t.Errorf("duplicate ID on %s: %s", loc, a.Val)
					}
					pages[base.Path][a.Val] = true
				case "href", "src":
					dest, err := base.Parse(a.Val)
					if err != nil {
						t.Fatal(err)
					}
					if dest.Host == base.Host {
						links = append(links, dest)
					} else if dest.Host == "pkg.go.dev" {
						references[dest.String()] = dest
					} else if dest.Host == "github.com" {
						checkRepositoryLink(t, dest)
					}
				}
			}
		}
	}
	checkAPIReferences(t, references)
	var rows []result
	if err := json.Unmarshal(publicGet(t, client, "/search.json", pagePolicy).Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		dest, err := url.Parse(row.URL)
		if err != nil || row.Title == "" || strings.TrimSpace(row.Text) == "" {
			t.Fatalf("bad search entry %q", row.URL)
		}
		links = append(links, dest)
	}
	assets := map[string]bool{}
	for _, dest := range links {
		if strings.HasPrefix(dest.Path, "/assets/") {
			if !assets[dest.Path] {
				publicGet(t, client, dest.Path, "public, max-age=31536000, immutable")
				assets[dest.Path] = true
			}
			continue
		}
		if pages[dest.Path] == nil || dest.Fragment != "" && !pages[dest.Path][dest.Fragment] {
			t.Errorf("broken link %s", dest)
		}
	}
	for _, name := range []string{"site.css", "search.js", "syntax.js", "highlight.min.js"} {
		publicGet(t, client, "/assets/"+name, "public, no-cache")
	}
	index := client.Get("/blog", 200).Body.String()
	for _, post := range posts {
		path := strings.TrimSuffix(strings.TrimPrefix(post, "content"), ".md")
		if pages[path] == nil || !strings.Contains(index, `href="`+path+`"`) {
			t.Errorf("missing article %s", path)
		}
	}
	for _, p := range []string{"/v0.1/guides/getting-started", "/blog/missing", "/releases", "/guides/missing"} {
		client.Get(p, 404)
	}
}

// Check the headers actually sent on both the first request and a cache hit.
func publicGet(t *testing.T, client *webtest.Session, path, policy string) *httptest.ResponseRecorder {
	t.Helper()
	first := client.Get(path, 200)
	tag := first.Result().Header.Get("ETag")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	req.Header.Set("If-None-Match", tag)
	cached := client.Do(req, 304)
	if cached.Body.Len() != 0 {
		t.Errorf("conditional GET %s returned a body", path)
	}
	for _, res := range []*httptest.ResponseRecorder{first, cached} {
		h := res.Result().Header
		if h.Get("Cache-Control") != policy || h.Get("ETag") != tag || len(h.Values("Set-Cookie")) > 0 {
			t.Errorf("GET %s (%d): cache policy %q, ETag %q, cookies %d", path, res.Code,
				h.Get("Cache-Control"), h.Get("ETag"), len(h.Values("Set-Cookie")))
		}
	}
	return first
}

// Check our own source and Markdown links offline, including simple heading slugs.
func checkRepositoryLink(t *testing.T, dest *url.URL) {
	t.Helper()
	ref, local := strings.CutPrefix(dest.Path, "/mbriggs/grail/")
	if !local {
		return
	}
	kind, path, _ := strings.Cut(ref, "/main/")
	repo := os.DirFS("../../..")
	info, err := fs.Stat(repo, path)
	if err != nil || (kind != "tree" && kind != "blob") || info.IsDir() != (kind == "tree") {
		t.Errorf("broken repository link %s", dest)
		return
	}
	if dest.Fragment == "" {
		return
	}
	body, err := fs.ReadFile(repo, path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(body)) {
		if strings.HasPrefix(line, "#") {
			title := strings.TrimSpace(strings.TrimLeft(line, "#"))
			if strings.ReplaceAll(strings.ToLower(title), " ", "-") == dest.Fragment {
				return
			}
		}
	}
	t.Errorf("missing repository heading %s", dest)
}

// Resolve links against the revision under test, even before it is published.
func checkAPIReferences(t *testing.T, refs map[string]*url.URL) {
	t.Helper()
	for link, dest := range refs {
		path := strings.TrimPrefix(dest.Path, "/")
		if pkg, local := strings.CutPrefix(path, "github.com/mbriggs/grail/"); local {
			if _, exists := packageGuides[pkg]; !exists {
				t.Errorf("unknown public package in %s", link)
				continue
			}
			if dest.Fragment == "" {
				continue
			}
		}
		cmd := testcases.GoCommand(t.Context(), "doc", "-c", "-short", path, dest.Fragment)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("unresolved API link %s: %v\n%s", link, err, out)
		}
	}
}

func TestAnchors(t *testing.T) {
	for _, s := range []string{
		"# Page\n\nSummary\n\n## Missing",
		"no title",
		"# Title\n\nSummary\n\n## First {#x}\n\n## Second {#x}",
		"# Title\n\nSummary\n\n## {#empty}",
		"# Title\n\nSummary\n\n## See *[the shop](/guides/shop)* {#shop}",
	} {
		if _, err := readGuide([]byte(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	doc, err := readGuide([]byte("# Title\n\nSummary\n\n## Flag *low* stock {#low-stock}\n\n### Save one item {#save}"))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Headings) != 1 || doc.Headings[0].Title != "Flag low stock" || doc.Headings[0].URL != "#low-stock" {
		t.Fatalf("sections %v", doc.Headings)
	}
	for _, anchor := range []string{`<a href="#low-stock">Flag <em>low</em> stock</a>`, `<a href="#save">Save one item</a>`} {
		if !strings.Contains(string(doc.HTML), anchor) {
			t.Errorf("missing %s in %s", anchor, doc.HTML)
		}
	}
	t.Run("search the rendered section", func(t *testing.T) {
		const source = "# Guide\n\nSummary.\n\n## Flag *low* stock {#low-stock}\n\n" +
			"See [the shop](/guides/shop).\n\n### Save one item {#save}\n\n" +
			"```go\nif n < 5 && open {\n}\n```\n\n## Order more {#order}\n\nBuy two."
		page, readErr := readGuide([]byte(source))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if len(page.Headings) != 2 || page.Headings[0].Text != "See the shop. Save one item if n < 5 && open { }" ||
			page.Headings[1].Text != "Buy two." {
			t.Errorf("indexed sections %#v", page.Headings)
		}
	})
}

func TestGuideSummary(t *testing.T) {
	guide := func(summary string) (document, error) {
		return readGuide([]byte("# Read a price\n\n" + summary + "\n\n## Price {#price}\n\nSee [the shop](/guides/shop)."))
	}
	for _, s := range []string{"[shop](/guides/shop)", "Open `/portrait`.", "**Important**", "Read <em>both</em>.", "   "} {
		if _, err := guide(s); err == nil || !strings.Contains(err.Error(), "plain text") {
			t.Errorf("summary %q: %v", s, err)
		}
	}
	doc, err := guide("A mug costs $4.\nWhat about a plate?")
	if err != nil || doc.Summary != "A mug costs $4. What about a plate?" || !strings.Contains(string(doc.HTML), `href="/guides/shop"`) {
		t.Fatalf("summary %q, body %q, error %v", doc.Summary, doc.HTML, err)
	}
	doc, err = readGuide([]byte("# A form\n\nUse a label.\n\n## Fields {#fields}\n\n<label>Name</label> and `<label>`."))
	if err != nil || strings.Contains(string(doc.HTML), "<label>") || !strings.Contains(string(doc.HTML), "<code>&lt;label&gt;</code>") {
		t.Fatalf("raw tags must stay out of the page and code examples must stay literal: %s, %v", doc.HTML, err)
	}
}

func TestBrowserReading(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("GRAIL_RELOAD_VIEWS", "0")
	site, err := Routes()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(web.WithHealth(site))
	defer server.Close()
	cmd := testcases.Node(t.Context(), "testdata/read.mjs", server.URL)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("%v\n%s", runErr, out)
	}
}

func TestBrowserTutorial(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	cmd := testcases.Node(t.Context(), "testdata/tutorial.mjs")
	cmd.Env = append(os.Environ(), "GRAIL_ENV=development", "GRAIL_SQLITE_PATH=", "GRAIL_APP_TEST_URL=", "GRAIL_ADDR=127.0.0.1:0", "GOWORK=off")
	if raw := os.Getenv("GRAIL_TEST_URL"); raw != "" {
		for _, name := range []string{"GUIDE_DEV_URL", "GUIDE_TEST_URL", "GUIDE_RESTORE_URL", "GUIDE_DEPOT_URL"} {
			cmd.Env = append(cmd.Env, name+"="+testdb.Postgres(t, raw).Config().ConnString())
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestPackageDirectory(t *testing.T) {
	cmd := testcases.GoCommand(t.Context(), "list", "./...")
	cmd.Dir = "../../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, path := range strings.Fields(string(out)) {
		name := strings.TrimPrefix(path, "github.com/mbriggs/grail/")
		top, _, _ := strings.Cut(name, "/")
		if slices.Contains([]string{"examples", "tools", "cmd", "internal"}, top) || strings.Contains(name, "/internal/") {
			continue
		}
		want = append(want, name)
	}
	if got := slices.Sorted(maps.Keys(packageGuides)); !slices.Equal(got, want) {
		t.Fatalf("API directory %v, want %v", got, want)
	}
}

func TestAuthorReload(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.CopyFS("web", source); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_RELOAD_VIEWS", "1")
	handler, err := Routes()
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, origin)
	const page = "/guides/getting-started"
	before := client.Get(page, 200)
	for _, path := range []string{page, "/search.json", "/sitemap.xml"} {
		if policy := client.Get(path, 200).Header().Get("Cache-Control"); !strings.Contains(policy, "no-cache") {
			t.Errorf("browser can reuse stale %s during reload: %s", path, policy)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile("web/"+path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("content/getting-started.md", "# Edited guide\n\nSummary.\n\n## Broken")
	client.Get(page, 500)
	write("content/getting-started.md", "# Edited guide\n\nSummary.\n\n## New section {#kept}\n\nSearchable phrase.")
	write("views/shared/_contents.html.grail", "<p>Updated partial</p>")
	css := "body { color: teal; }"
	write("assets/site.css", css)
	after := client.Get(page, 200)
	for _, want := range []string{"Edited guide", "Updated partial", `id="kept"`} {
		if !strings.Contains(after.Body.String(), want) {
			t.Errorf("reload omitted %q", want)
		}
	}
	if before.Header().Get("ETag") == after.Header().Get("ETag") {
		t.Error("stale validator")
	}
	path := fmt.Sprintf("/assets/site-%x.css", sha256.Sum256([]byte(css)))
	if strings.Contains(before.Body.String(), path) || !strings.Contains(after.Body.String(), path) {
		t.Error("stylesheet link did not follow the edited bytes")
	}
	if got := client.Get(path, 200).Body.String(); got != css {
		t.Fatal(got)
	}
	if !strings.Contains(client.Get("/search.json", 200).Body.String(), "Searchable phrase.") {
		t.Error("stale search index")
	}
	if got := client.Get("/assets/site.css", 200).Body.String(); got != css {
		t.Fatal(got)
	}
}
