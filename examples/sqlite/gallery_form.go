package sqlite

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// GalleryFormLimit allows for URL encoding and the other form fields.
const GalleryFormLimit = 3*galleryEditorLimit + 4096

var galleryForm = template.Must(template.New("gallery").Parse(`<!doctype html>
<meta charset="utf-8">
<title>Edit gallery for {{.Name}}</title>
<link rel="stylesheet" href="/assets/trix.css">
<script defer src="/assets/trix.js"></script>
{{if .Uploads}}
<meta name="csrf-token" content="{{.Token}}">
<script defer src="/assets/activestorage.js"></script>
<script defer src="/assets/gallery.js"></script>
{{end}}
<form method="post">
<input type="hidden" name="authenticity_token" value="{{.Token}}">
<input type="hidden" name="version" value="{{.Version}}">
<input type="hidden" id="body" name="gallery" value="{{.Editor}}">
<trix-editor class="trix-content" input="body" {{if .Uploads}}data-direct-upload-url="/products/{{.ID}}/gallery/{{.Version}}/uploads"{{end}} aria-label="Gallery"></trix-editor>
<output role="status"></output>
<button type="submit">Save gallery</button>
</form>
<a href="?preview=1">View gallery</a>`))

// Form handles GET and POST /products/{id}/gallery behind destination
// authorization and web.FormsWithLimit. Provide a request-local Gallery.
func (g Gallery) Form(w http.ResponseWriter, r *http.Request) {
	id, err := web.ID(r)
	if err == nil {
		switch r.Method {
		case "GET", "HEAD":
			err = g.showForm(w, r, id)
		case "POST":
			err = g.submit(w, r, id)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			http.Error(w, "Method not allowed.", 405)
		}
	}
	if err != nil {
		web.Failure(w, r, err)
	}
}

func (g Gallery) showForm(w http.ResponseWriter, r *http.Request, id int64) error {
	row, err := inventory.Products.Find(r.Context(), g.DB, id)
	if err != nil {
		return err
	}
	return web.Send(r.Context(), w, func(out http.ResponseWriter) error {
		out.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Query().Get("preview") == "1" {
			content, err := g.Render(r.Context(), row.Gallery)
			if err != nil {
				return err
			}
			_, err = out.Write([]byte("<!doctype html><meta charset=utf-8><article>" + string(content.HTML) + "</article>"))
			return err
		}
		editor, err := g.Edit(r.Context(), row.Gallery)
		if err != nil {
			return err
		}
		return galleryForm.Execute(out, struct {
			Name, Token, Editor string
			Version, ID         int64
			Uploads             bool
		}{row.Name, web.Token(r), editor, row.LockVersion, id, g.pending != nil})
	})
}

func (g Gallery) submit(w http.ResponseWriter, r *http.Request, id int64) error {
	version, vErr := params.Scalar[int64](r.PostForm["version"])
	body, bErr := params.Scalar[string](r.PostForm["gallery"])
	if vErr != nil || version < 0 || bErr != nil || r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		http.Error(w, "Invalid gallery submission.", 400)
		return nil
	}
	err := g.Save(r.Context(), id, version, body)
	switch {
	case err == nil:
		return web.Redirect(w, r, "/products/"+strconv.FormatInt(id, 10)+"/gallery", 0)
	case report.Single(err) && errors.Is(err, record.ErrStale):
		http.Error(w, "The product or a photo changed. Reload before editing.", 409)
	case errors.Is(err, errGallery):
		http.Error(w, "Invalid gallery content.", 422)
	default:
		return err
	}
	return nil
}
