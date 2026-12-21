package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	record "github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
)

func TestProductGallery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := photoShop(t)
	refs, err := signed.New[string]("catalog.gallery", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g := Gallery{Photos: a, References: refs, Visible: func(int64) bool { return true }}
	const prose = "https://example.org me@example.org"
	shown, err := g.Render(ctx, prose)
	if err != nil || shown.Text != prose || !strings.Contains(string(shown.HTML), `href="https://example.org"`) || strings.Contains(string(shown.HTML), "mailto:") {
		t.Fatal(shown, err)
	}
	original := a.upload(t, 32)
	original.Filename = "tea.png"
	a.attach(t, 1, original)
	a.attach(t, 2, original)
	figure := func(id int64, caption string) string {
		t.Helper()
		row, findErr := inventory.ProductPhotos.Find(ctx, sqlite.Wrap(a.DB), id)
		if findErr != nil {
			t.Fatal(findErr)
		}
		markup, findErr := g.Figure(row, caption)
		if findErr != nil {
			t.Fatal(findErr)
		}
		return markup
	}
	one, two, again := figure(1, "<b>one</b>"), figure(2, " "), figure(1, "again")
	source := "<div>" + one + two + again + "</div>"
	t.Run("source order", func(t *testing.T) {
		probe := g
		for _, tc := range []struct {
			body string
			want []int64
		}{
			{source, []int64{1, 2}},
			{"<div>" + two + one + two + "</div>", []int64{2, 1}},
		} {
			var seen []int64
			probe.Visible = func(id int64) bool {
				seen = append(seen, id)
				return true
			}
			if _, renderErr := probe.Render(t.Context(), tc.body); renderErr != nil || !slices.Equal(seen, tc.want) {
				t.Errorf("checked products %v, want %v, err %v", seen, tc.want, renderErr)
			}
		}
	})
	save := func(version int64, body string, want error) {
		t.Helper()
		if saveErr := g.Save(ctx, 1, version, body); !errors.Is(saveErr, want) {
			t.Fatal(saveErr, want)
		}
	}
	check := func(version int64, want string) {
		t.Helper()
		row, findErr := inventory.Products.Find(ctx, sqlite.Wrap(b.DB), 1)
		if findErr != nil || row.LockVersion != version {
			t.Fatal(row, findErr)
		}
		view, findErr := g.Render(ctx, row.Gallery)
		if got := strings.Count(string(view.HTML), `<img src="/photos/`); got != strings.Count(want, "[") {
			t.Fatalf("expected one thumbnail per visible caption, got %d for %q", got, want)
		}
		if findErr != nil || view.Text != want || strings.Contains(string(view.HTML), "<b>") || strings.Contains(string(view.HTML), "sgid") {
			t.Fatal(view, findErr)
		}
	}
	for _, bad := range []string{
		"<div>text" + one + "</div>", "<div>" + strings.Repeat(one, 33) + "</div>",
		"<div>" + strings.Replace(one, "sgid", "SGID", 1) + "</div>",
		"<div>" + strings.Replace(one, "gallery", "list", 1) + "</div>",
		"<div>" + strings.Replace(one, "data-trix-attributes=", "data-trix-attributes='{}' ignored=", 1) + "</div>",
		"<div>" + strings.Replace(one, "data-trix-attachment=", "data-trix-attachment='{}' ignored=", 1) + "</div>",
		"<div>" + strings.Replace(one, "data-trix-attachment=", "data-trix-attachment='{\"sgid\":\"bad\"}' ignored=", 1) + "</div>",
		strings.Repeat(" ", galleryEditorLimit+1), strings.Repeat("x", galleryStorageLimit+1), "<div>\xff</div>", "<div>\x00</div>",
	} {
		save(0, bad, errGallery)
	}
	check(0, "")
	// An editor preview can exceed the persisted size limit.
	nearLimit := strings.Repeat("a", galleryStorageLimit-len(source)) + source
	edit, err := g.Edit(ctx, nearLimit)
	if err != nil || len(edit) <= galleryStorageLimit || canonicalGallery(t, edit) != nearLimit {
		t.Fatal("expanded editor", len(edit), err)
	}
	source = strings.Replace(source, "</figure>", "<figcaption>spoof</figcaption></figure>", 1)
	save(0, source, nil)
	check(1, "[<b>one</b>][tea.png][again]")
	reordered := "<div>" + again + two + "</div>"
	save(1, reordered, nil)
	save(1, source, record.ErrStale)
	check(2, "[again][tea.png]")
	g.Visible = func(id int64) bool { return id == 2 }
	check(2, "[tea.png]")
	if edit, err := g.Edit(ctx, reordered); err != nil || canonicalGallery(t, edit) != "<div>"+two+"</div>" {
		t.Fatal(edit, err)
	}
	groups := "<blockquote><div>" + one + again + "</div></blockquote>" + reordered
	if edit, err := g.Edit(ctx, groups); err != nil || canonicalGallery(t, edit) != "<div>"+two+"</div>" {
		t.Fatal(edit, err)
	}
	if view, err := g.Render(ctx, groups); err != nil || view.Text != "[tea.png]" || strings.Contains(string(view.HTML), "blockquote") {
		t.Fatal(view, err)
	}
	save(2, groups, record.ErrStale)
	save(2, source, record.ErrStale)
	g.Visible = func(int64) bool { return true }
	b.attach(t, 1, original)
	save(2, reordered, record.ErrStale)
	check(2, "[tea.png]")
	save(2, "<div>"+two+"</div>", nil)
	check(3, "[tea.png]")
	save(3, "", nil)
	check(4, "")
	// The two source tables enforce uniqueness independently.
	t.Run("ambiguous source", func(t *testing.T) {
		ctx := t.Context()
		row, err := inventory.ProductPhotos.Find(ctx, sqlite.Wrap(a.DB), 2)
		if err != nil {
			t.Fatal(err)
		}
		f := inventory.GalleryPhotos
		_, err = f.Create(ctx, sqlite.Wrap(a.DB), f.AccessToken.Set(row.AccessToken), f.ProductID.Set(1), f.BlobKey.Set("other"), f.Filename.Set("other.png"))
		if err != nil {
			t.Fatal(err)
		}
		body := "<div>" + two + "</div>"
		if _, err := g.Render(ctx, body); !errors.Is(err, errGallery) {
			t.Errorf("ambiguous photo displayed, got %v", err)
		}
		if err := g.Save(ctx, 1, 4, body); !errors.Is(err, errGallery) {
			t.Errorf("ambiguous photo saved, got %v", err)
		}
	})
}

func TestRailsProductGallery(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx := t.Context()
	a, _ := photoShop(t)
	refs, err := signed.New[string]("catalog.gallery", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g := Gallery{Photos: a, References: refs, Visible: func(int64) bool { return true }}
	photo := a.upload(t, 32)
	photo.Filename = "tea.png"
	a.attach(t, 1, photo)
	a.attach(t, 2, photo)
	var figures []string
	for i, caption := range []string{"removed", " ", "茶 & <cake>"} {
		row, findErr := inventory.ProductPhotos.Find(ctx, sqlite.Wrap(a.DB), int64(i%2+1))
		if findErr != nil {
			t.Fatal(findErr)
		}
		figure, findErr := g.Figure(row, caption)
		if findErr != nil {
			t.Fatal(findErr)
		}
		figures = append(figures, figure)
	}
	cmd := testcases.Ruby(ctx, "-I"+root+"/activesupport/lib", "-I"+root+"/actiontext/lib", "-I"+root+"/activemodel/lib", "testdata/gallery.rb")
	quoted := "<div>Between</div><blockquote><div>" + figures[1] + figures[2] + "</div></blockquote>"
	// A nested preview is not an independent reference.
	withPreview := strings.Replace(figures[2], "</figure>", figures[0]+"</figure>", 1)
	cmd.Stdin = strings.NewReader("<div>" + figures[0] + figures[1] + withPreview + "</div>" + quoted)
	out, err := cmd.CombinedOutput()
	var ruby [2]string
	if err != nil || json.Unmarshal(out, &ruby) != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if saveErr := g.Save(ctx, 1, 0, ruby[0]); saveErr != nil {
		t.Fatal(saveErr)
	}
	row, err := inventory.Products.Find(ctx, sqlite.Wrap(a.DB), 1)
	if err != nil {
		t.Fatal(err)
	}
	editor, err := g.Edit(ctx, row.Gallery)
	if err != nil || canonicalGallery(t, editor) != "<div>"+figures[2]+figures[1]+"</div>"+quoted {
		t.Fatal(editor, err)
	}
	shown, err := g.Render(ctx, row.Gallery)
	if err != nil || shown.Text != ruby[1] || !strings.HasPrefix(shown.Text, "[茶 & <cake>][tea.png]") {
		t.Fatal(shown, ruby[1], err)
	}
}

func TestBrowserProductGallery(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	ctx := t.Context()
	a, b := photoShop(t)
	refs, err := signed.New[string]("catalog.gallery", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g := Gallery{Photos: a, References: refs, Visible: func(int64) bool { return true }}
	photo := a.upload(t, 32)
	photo.Filename = "tea.png"
	a.attach(t, 1, photo)
	a.attach(t, 2, photo)
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{token}", a)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		testcases.WriteString(t, w, `<!doctype html><input id="body" type="hidden"><trix-editor input="body"></trix-editor>`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	var figures []string
	for i, caption := range []string{"remove", "middle", "last"} {
		row, findErr := inventory.ProductPhotos.Find(ctx, sqlite.Wrap(a.DB), int64(i%2+1))
		if findErr != nil {
			t.Fatal(findErr)
		}
		figure, findErr := g.Figure(row, caption)
		if findErr != nil {
			t.Fatal(findErr)
		}
		figures = append(figures, figure)
	}
	source := "<div>Before <strong>tea</strong></div><div>" + strings.Join(figures, "") + "</div><div>After</div>"
	if saveErr := g.Save(ctx, 1, 0, source); saveErr != nil {
		t.Fatal(saveErr)
	}
	roundTrip := func(mode string, version int64, want string) string {
		t.Helper()
		row, findErr := inventory.Products.Find(ctx, sqlite.Wrap(b.DB), 1)
		if findErr != nil || row.LockVersion != version || strings.Contains(row.Gallery, "/photos/") {
			t.Fatal(row, findErr)
		}
		edit, findErr := g.Edit(ctx, row.Gallery)
		if findErr != nil {
			t.Fatal(findErr)
		}
		timeout, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := testcases.Node(timeout, "testdata/gallery.mjs", server.URL, mode)
		cmd.Stdin = strings.NewReader(edit)
		data, findErr := cmd.CombinedOutput()
		if findErr != nil {
			t.Fatalf("%v: %s", findErr, data)
		}
		if saveErr := g.Save(ctx, 1, version, string(data)); saveErr != nil {
			t.Fatalf("%v: %s", saveErr, data)
		}
		saved, findErr := inventory.Products.Find(ctx, sqlite.Wrap(b.DB), 1)
		if findErr != nil {
			t.Fatal(findErr)
		}
		view, findErr := g.Render(ctx, saved.Gallery)
		if findErr != nil || view.Text != want || !strings.Contains(string(view.HTML), "<strong>tea</strong>") {
			t.Fatal(view, findErr)
		}
		return string(data)
	}
	roundTrip("edit", 1, "Before tea\n[Tea <green> & cake][middle]\nAfter")
	old := roundTrip("remove", 2, "Before tea\n[Tea <green> & cake]\nAfter")
	b.attach(t, 1, photo)
	if saveErr := g.Save(ctx, 1, 3, old); !errors.Is(saveErr, record.ErrStale) {
		t.Fatal(saveErr)
	}
	roundTrip("revoked", 3, "Before tea\nAfter")

	row, err := inventory.ProductPhotos.Find(ctx, sqlite.Wrap(a.DB), 1)
	if err != nil {
		t.Fatal(err)
	}
	one, err := g.Figure(row, "one")
	if err != nil {
		t.Fatal(err)
	}
	two := figures[1]
	source = "<div>Before <strong>tea</strong></div><div>" + one + two + "</div><div>Between</div><blockquote><div>" + two + one + "</div></blockquote><div>After</div>"
	if saveErr := g.Save(ctx, 1, 4, source); saveErr != nil {
		t.Fatal(saveErr)
	}
	editor, err := g.Edit(ctx, source)
	if err != nil || canonicalGallery(t, editor) != source {
		t.Fatal(editor, err)
	}
	old = roundTrip("groups", 5, "Before tea\n[one][middle]\nBetween\n[middle][changed]\nAfter")
	if strings.Contains(old, "<blockquote>") || strings.Count(old, "attachment-gallery--2") != 2 {
		t.Fatal(old)
	}
	if _, err := inventory.ProductPhotos.Destroy(ctx, sqlite.Wrap(b.DB), 2); err != nil {
		t.Fatal(err)
	}
	if err := g.Save(ctx, 1, 6, old); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	roundTrip("detached", 6, "Before tea\n[one]\nBetween\n[changed]\nAfter")
}

func canonicalGallery(t *testing.T, source string) string {
	t.Helper()
	doc, err := galleryLinks.ParseGallery(source)
	if err != nil {
		t.Fatal(err)
	}
	// These parser fixtures use literal IDs in place of signed tokens.
	verified, err := doc.Verify(func(token string) (string, error) { return token, nil })
	if err != nil {
		t.Fatal(err)
	}
	markup, err := verified.Stored()
	if err != nil {
		t.Fatal(err)
	}
	return markup
}

func TestGalleryProseBoundary(t *testing.T) {
	const product = `<a href="/products/42">Related product</a>`
	if got := canonicalGallery(t, product+`<a href="mailto:sales@example.org">contact</a>`); got != product+"<a>contact</a>" {
		t.Fatal(got)
	}
	// Only the composed caption and identity survive the browser round trip.
	const figure = `<figure data-trix-attachment='{"sgid":"x","url":"spoof","filename":"spoof","content":"spoof"}' data-trix-attributes='{"caption":"Tea","presentation":"gallery","sgid":"spoof"}'><figcaption>spoof</figcaption></figure>`
	const group = "<div>" + figure + "</div>"
	const prose = `<div onclick="spoof"><strong>Before</strong><script>spoof</script></div>`
	const after = `<div><a href="javascript:spoof">After</a></div>`
	nested := strings.Replace(group, "</figure>", strings.Replace(figure, "Tea", "discarded", 1)+"</figure>", 1)
	if canonicalGallery(t, nested) != canonicalGallery(t, group) {
		t.Fatal("preview child became an attachment")
	}
	canonical := canonicalGallery(t, prose+group+after)
	if strings.Contains(canonical, "spoof") || !strings.HasPrefix(canonical, "<div><strong>Before</strong></div>") || !strings.HasSuffix(canonical, "<div><a>After</a></div>") || canonicalGallery(t, canonical) != canonical {
		t.Fatal(canonical)
	}
	for _, source := range []string{group + group, "<blockquote>" + group + "</blockquote>", group + prose + "<blockquote>" + group + after + "</blockquote>"} {
		got := canonicalGallery(t, source)
		if strings.Contains(got, "spoof") || canonicalGallery(t, got) != got || strings.Count(got, "<figure") != strings.Count(source, "<figure") {
			t.Fatal(got)
		}
	}
	// The HTML parser closes svg before div. Only the repaired HTML group survives.
	if canonicalGallery(t, "<svg>"+group+"</svg>") != canonicalGallery(t, group) {
		t.Fatal("unexpected foreign markup")
	}
	for _, source := range []string{strings.Repeat(group, 33), "<a>" + group + "</a>", "<svg><foreignObject>" + group + "</foreignObject></svg>", figure, prose + "<div>" + figure + "<span>text</span></div>"} {
		if _, err := galleryLinks.ParseGallery(source); !errors.Is(err, errGallery) {
			t.Fatal("unexpected gallery", source, err)
		}
	}
}

// A Trix gallery reference can be reopened by a different Action Text editor
// without taking its caption or display markup from the client.
func TestGalleryEditorAttachment(t *testing.T) {
	ctx := t.Context()
	shop, _ := photoShop(t)
	refs, err := signed.New[string]("catalog.gallery", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g := Gallery{Photos: shop, References: refs, Visible: func(int64) bool { return true }}
	shop.attach(t, 1, shop.upload(t, 32))
	photo, err := inventory.ProductPhotos.Find(ctx, sqlite.Wrap(shop.DB), 1)
	if err != nil {
		t.Fatal(err)
	}
	figure, err := g.Figure(photo, "untrusted")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := richtext.Scan(figure, refs.Verify)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := doc.WithMissing(func(id string) string {
		if id != photo.AccessToken {
			t.Fatal("wrong photo")
		}
		return "Photo unavailable"
	}).Editor(nil, "?")
	if err != nil || removed.HTML != "Photo unavailable" {
		t.Fatal(removed, err)
	}
	labels := map[string]string{photo.AccessToken: "Tea"}
	// A linked Trix photo already has a destination. Only standalone
	// occurrences get the product link.
	mixed, err := richtext.Scan(`<a href="https://example.org/">`+figure+`</a>`+figure, refs.Verify)
	if err != nil {
		t.Fatal(err)
	}
	display, err := mixed.DisplayWith(labels, "?", func(ref richtext.Inline) (template.HTML, error) {
		if ref.InLink {
			return "", nil
		}
		// #nosec G203 -- The fixture uses a constant link around an HTML-escaped label.
		return template.HTML(`<a href="/products/1">` + template.HTMLEscapeString(ref.Label) + `</a>`), nil
	})
	if err != nil || display.HTML != `<a href="https://example.org/">Tea</a><a href="/products/1">Tea</a>` {
		t.Fatal(display, err)
	}
	editor, err := doc.EditorWith(labels, "?", func(_, label string) (string, template.HTML, error) {
		// #nosec G203 -- The test editor inserts only an escaped label inside a constant bold tag.
		return "application/vnd.catalog.photo", template.HTML("<b>" + template.HTMLEscapeString(label) + "</b>"), nil
	})
	if err != nil || editor.Text != "Tea" || !strings.Contains(string(editor.HTML), `content="&lt;b&gt;Tea&lt;/b&gt;"`) || strings.Contains(string(editor.HTML), "untrusted") {
		t.Fatal(editor, err)
	}
}
