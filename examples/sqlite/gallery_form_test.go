package sqlite

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

const galleryPath = "/products/1/gallery"

func galleryShop(t *testing.T) (Gallery, Photos) {
	t.Helper()
	a, b := photoShop(t)
	refs, err := signed.New[string]("catalog.gallery", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g := Gallery{Photos: a, References: refs, Visible: func(int64) bool { return true }}
	var figures []string
	for i, name := range []string{"Tea", "Cake"} {
		id := int64(i + 1)
		photo := a.upload(t, 128+i)
		photo.Filename = name + ".png"
		a.attach(t, id, photo)
		row, err := inventory.ProductPhotos.Find(t.Context(), sqlite.Wrap(a.DB), id)
		if err != nil {
			t.Fatal(err)
		}
		figure, err := g.Figure(row, name)
		if err != nil {
			t.Fatal(err)
		}
		figures = append(figures, figure)
	}
	if err := g.Save(t.Context(), 1, 0, "<div>"+strings.Join(figures, "")+"</div>"); err != nil {
		t.Fatal(err)
	}
	return g, b
}

func TestGalleryForm(t *testing.T) {
	t.Parallel()
	g, b := galleryShop(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/products/{id}/gallery", g.Form)
	s := webtest.New(t, web.FormProtection{MaxBytes: GalleryFormLimit}.Handler(mux), "https://shop.example")
	form := s.Get(galleryPath, 200)
	token := webtest.Token(t, form)
	s.Get("/products/bad/gallery", 404)
	s.Get("/products/42/gallery", 404)
	s.Post(galleryPath, nil, 403)
	post := func(version, body []string, status int) {
		t.Helper()
		w := s.Post(galleryPath+"?version=1", url.Values{"authenticity_token": {token}, "gallery": body, "version": version}, status)
		if status == 303 {
			webtest.AssertRedirect(t, w, galleryPath)
		}
	}
	v := []string{"1"}
	post(nil, []string{""}, 400)
	post([]string{"1", "1"}, []string{""}, 400)
	post(v, nil, 400)
	post(v, []string{"", ""}, 400)
	post(v, []string{"<div><figure></figure></div>"}, 422)
	post(v, []string{strings.Repeat("x", galleryEditorLimit+1)}, 422)
	post(v, []string{strings.Repeat("&", GalleryFormLimit/3+1)}, 413)
	before, err := inventory.Products.Find(t.Context(), sqlite.Wrap(b.DB), 1)
	if err != nil || before.LockVersion != 1 {
		t.Fatal(before, err)
	}
	g.Visible = func(id int64) bool { return id == 1 }
	revoked := http.NewServeMux()
	revoked.HandleFunc("/products/{id}/gallery", g.Form)
	denied := webtest.New(t, web.FormProtection{MaxBytes: GalleryFormLimit}.Handler(revoked), "https://shop.example")
	view := denied.Get(galleryPath, 200)
	if strings.Contains(view.Body.String(), "Cake") {
		t.Fatal("revoked caption")
	}
	denied.Post(galleryPath, url.Values{"authenticity_token": {webtest.Token(t, view)}, "gallery": {before.Gallery}, "version": v}, 409)
	post(v, []string{"<div>Tea<script>bad()</script></div>"}, 303)
	post(v, []string{"stale"}, 409)
	preview := s.Get(galleryPath+"?preview=1", 200)
	if !strings.Contains(preview.Body.String(), "<article><div>Tea</div></article>") {
		t.Fatal(preview.Body)
	}
	post([]string{"2"}, []string{""}, 303)
	row, err := inventory.Products.Find(t.Context(), sqlite.Wrap(b.DB), 1)
	if err != nil || row.Gallery != "" || row.LockVersion != 3 {
		t.Fatal(row, err)
	}
}

func TestBrowserGalleryForm(t *testing.T) {
	pw := testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	g, b := galleryShop(t)
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{token}", g.Photos)
	for name, file := range map[string]string{"trix.css": "trix.css", "trix.js": "trix.umd.js"} {
		mux.HandleFunc("GET /assets/"+name, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join(pw, "../trix/dist", file))
		})
	}
	submitted := make(chan string, 3)
	mux.HandleFunc("/products/{id}/gallery", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			select {
			case submitted <- r.PostForm.Get("gallery"):
			default:
				t.Error("unexpected extra form submission")
			}
		}
		g.Form(w, r)
	})
	mux.HandleFunc("POST /detach", func(w http.ResponseWriter, r *http.Request) {
		if _, err := inventory.ProductPhotos.Destroy(r.Context(), sqlite.Wrap(b.DB), 2); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	})
	server := httptest.NewServer(web.FormProtection{MaxBytes: GalleryFormLimit}.Handler(mux))
	defer server.Close()
	cmd := testcases.Node(ctx, "testdata/gallery_form.mjs", server.URL+galleryPath)
	var browser struct{ Editor, Display string }
	out, err := cmd.CombinedOutput()
	if err != nil || json.Unmarshal(out, &browser) != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(submitted) != 3 {
		t.Fatal("expected three submissions", len(submitted))
	}
	row, err := inventory.Products.Find(ctx, sqlite.Wrap(b.DB), 1)
	if err != nil || row.LockVersion != 2 || strings.Contains(row.Gallery, "/photos/") {
		t.Fatal(row, err)
	}
	cmd = testcases.Ruby(ctx, "-I"+root+"/activesupport/lib", "-I"+root+"/actiontext/lib", "-I"+root+"/activemodel/lib", "testdata/gallery.rb", "form")
	cmd.Stdin = strings.NewReader(<-submitted)
	out, err = cmd.CombinedOutput()
	var ruby [3]string
	if err != nil || json.Unmarshal(out, &ruby) != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if canonicalGallery(t, browser.Editor) != row.Gallery || canonicalGallery(t, ruby[0]) != row.Gallery ||
		ruby[1] != "[Cake & <tea>][Tea]" || ruby[2] != browser.Display {
		t.Fatal(row.Gallery, ruby, browser.Display)
	}
	shown, err := g.Render(ctx, row.Gallery)
	if err != nil || shown.Text != "[Tea]" {
		t.Fatal(shown, err)
	}
}
