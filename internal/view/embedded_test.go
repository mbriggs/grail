package view_test

import (
	"embed"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/view"
)

//go:embed testdata/embedded
var embeddedFiles embed.FS

type page struct{ Title string }

type otherHelper struct{ Brand int }

const embeddedPage view.Entry[helper, page] = "page"

func loadEmbedded(t testing.TB, entries ...view.Binding) *view.Set {
	t.Helper()
	set, err := view.LoadEmbedded(embeddedFiles, "testdata/embedded", entries...)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func show(t testing.TB, set *view.Set) string {
	t.Helper()
	var b strings.Builder
	if err := view.ExecuteHTML(set.Snapshot(), &b, embeddedPage, helper{Brand: "Grail"}, page{"<Hi>"}, true); err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(b.String(), "\n", "")
}

func TestEmbeddedViews(t *testing.T) {
	const plain, wrapped = "<h1>Grail: &lt;Hi&gt;</h1>", "<main><h1>Grail: &lt;Hi&gt;</h1></main>"
	named := embeddedPage.WithLayout("wide")
	first := loadEmbedded(t, named)
	// The same page with another layout is another page.
	if got := show(t, loadEmbedded(t, embeddedPage.WithoutLayout())); got != plain {
		t.Error("without a layout:", got)
	}
	// So is one whose own function finds another layout.
	for layout, want := range map[string]string{"": plain, "layouts/wide": wrapped} {
		own := view.WithLayout(embeddedPage, ".", func(func(string) error) (string, error) { return layout, nil })
		if got := show(t, loadEmbedded(t, own)); got != want {
			t.Errorf("with %q: %s", layout, got)
		}
	}
	again := testing.AllocsPerRun(20, func() { loadEmbedded(t, named) })
	compile := testing.AllocsPerRun(20, func() {
		if _, err := view.LoadEmbedded(embeddedFiles, "testdata/embedded", named, view.Handler{Suffix: ".html.none", Translate: func(_, s string) (string, error) { return s, nil }}); err != nil {
			t.Fatal(err)
		}
	})
	if again > compile/4 {
		t.Errorf("a second load made %v allocations, and compiling %v", again, compile)
	}
	// Sharing ends with a reload.
	second := loadEmbedded(t, named)
	if err := second.Reload(fstest.MapFS{"page.html.grail": {Data: []byte("new")}, "layouts/wide.html.grail": {Data: []byte("{{ data }}")}}); err != nil {
		t.Fatal(err)
	}
	if got := show(t, second); got != "new" {
		t.Error("after its reload:", got)
	}
	if a, b := show(t, first), show(t, loadEmbedded(t, named)); a != wrapped || b != wrapped {
		t.Error("another set's reload changed", a, b)
	}
	for range 2 { // A failure isn't kept as a view.
		if _, err := view.LoadEmbedded(embeddedFiles, "testdata/embedded", view.Entry[helper, page]("missing")); err == nil {
			t.Error("a missing view loaded")
		}
	}
}

// Two receivers of one template are two views, and every set renders both.
func TestEmbeddedViewsAtOnce(t *testing.T) {
	const other view.Entry[otherHelper, page] = "page"
	receiver := otherHelper{Brand: 7}
	got := make([]string, 8)
	var running sync.WaitGroup
	for i := range got {
		running.Go(func() {
			set, err := view.LoadEmbedded(embeddedFiles, "testdata/embedded", embeddedPage, other)
			if err != nil {
				got[i] = err.Error()
				return
			}
			one, first := embeddedPage.Render(set.Snapshot(), helper{Brand: "Grail"}, page{"a"})
			two, second := other.Render(set.Snapshot(), receiver, page{"b"})
			got[i] = fmt.Sprint(one, first, two, second)
		})
	}
	running.Wait()
	for _, text := range got {
		if text != "<h1>Grail: a</h1>\n<nil><h1>7: b</h1>\n<nil>" {
			t.Errorf("%q", text)
		}
	}
}
