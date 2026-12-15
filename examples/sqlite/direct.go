package sqlite

import (
	"crypto/sha256"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type photoEdit struct {
	Key              string
	Editor           [32]byte
	Product, Version int64
}

type photoEditor struct {
	Photos
	uploads   *signed.Verifier[photoUpload]
	edits     *signed.Verifier[photoEdit]
	authorize func(*http.Request, int64) string
}

// Editor serves the photo form, Active Storage direct uploads and thumbnail
// links. Mount /assets/activestorage.js separately. authorize returns a
// stable editor ID for a permitted product, or an empty string to deny.
func (p Photos) Editor(secret []byte, authorize func(*http.Request, int64) string) (http.Handler, error) {
	uploads, err := signed.New[photoUpload]("catalog.photo.put", secret)
	if err != nil {
		return nil, err
	}
	edits, err := signed.New[photoEdit]("catalog.photo.attach", secret)
	if err != nil {
		return nil, err
	}
	e := photoEditor{p, uploads, edits, authorize}
	browser := http.NewServeMux()
	browser.HandleFunc("GET /products/{id}/photo", e.form)
	browser.HandleFunc("POST /products/{id}/photo/{version}/uploads", e.reserveUpload)
	browser.HandleFunc("POST /products/{id}/photo", e.save)
	mux := http.NewServeMux()
	mux.Handle("/products/", web.Forms(browser))
	mux.HandleFunc("PUT /uploads/{token}", e.put)
	mux.Handle("GET /photos/{token}", p)
	return mux, nil
}

var photoForm = template.Must(template.New("photo").Parse(`<!doctype html>
<meta name="csrf-token" content="{{.Token}}">
<script defer src="/assets/activestorage.js"></script>
<title>Edit photo</title>
<form method="post">
<input type="hidden" name="authenticity_token" value="{{.Token}}">
<label>Name <input required name="name" value="{{.Product.Name}}"></label>
<label>Photo <input type="file" required name="photo" accept="image/png,image/jpeg"
 data-direct-upload-url="/products/{{.Product.ID}}/photo/{{.Product.LockVersion}}/uploads"
 data-checksum-algorithm="sha256"></label>
<button>Save</button></form>`))

func (e photoEditor) editor(w http.ResponseWriter, r *http.Request) (int64, string) {
	id, err := web.ID(r)
	if err == nil && e.authorize != nil {
		if user := e.authorize(r, id); user != "" {
			return id, user
		}
	}
	http.NotFound(w, r)
	return 0, ""
}

func (e photoEditor) form(w http.ResponseWriter, r *http.Request) {
	id, user := e.editor(w, r)
	if user == "" {
		return
	}
	product, err := inventory.Products.Find(r.Context(), e.DB, id)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	photoForm.Execute(w, struct {
		Product inventory.Product
		Token   string
	}{product, web.Token(r)})
}

func (e photoEditor) reserveUpload(w http.ResponseWriter, r *http.Request) {
	id, user := e.editor(w, r)
	if user == "" {
		return
	}
	version, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || version < 0 {
		http.NotFound(w, r)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	upload, err := storage.ParseDirectUpload(data, photoLimit)
	if err != nil && !errors.Is(err, storage.ErrInvalidUpload) {
		w.WriteHeader(400)
		return
	}
	if err != nil || upload.Media != "image/png" && upload.Media != "image/jpeg" {
		w.WriteHeader(422)
		return
	}
	product, err := inventory.Products.Find(r.Context(), e.DB, id)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if product.LockVersion != version {
		w.WriteHeader(409)
		return
	}
	photo, err := e.reserve()
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	now := time.Now()
	put, err := e.uploads.SignURL(photoUpload{photo.key, upload}, now.Add(5*time.Minute))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	link, err := e.edits.SignURL(photoEdit{photo.key, sha256.Sum256([]byte(user)), id, version}, now.Add(30*time.Minute))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if err := upload.Respond(w, link, "/uploads/"+put); err != nil {
		report.Send(r.Context(), err, report.Options{Source: "photo.reservation", Unhandled: true})
	}
}

func (e photoEditor) put(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	grant, err := e.uploads.Verify(r.PathValue("token"))
	if err != nil || !photoDir.MatchString(grant.Key) {
		http.NotFound(w, r)
		return
	}
	if !grant.Accepts(r) {
		w.WriteHeader(422)
		return
	}
	err = e.publish(r.Context(), r.Body, grant)
	switch {
	case err == nil:
		w.WriteHeader(204)
	case errors.Is(err, errInvalidPhoto):
		w.WriteHeader(422)
	case errors.Is(err, fs.ErrNotExist):
		http.NotFound(w, r)
	default:
		web.Failure(w, r, err)
	}
}

func (e photoEditor) save(w http.ResponseWriter, r *http.Request) {
	id, user := e.editor(w, r)
	if user == "" {
		return
	}
	form := r.PostForm
	name := strings.TrimSpace(form.Get("name"))
	edit, err := e.edits.Verify(form.Get("photo"))
	if err != nil || len(form["photo"]) != 1 || edit.Product != id || edit.Editor != sha256.Sum256([]byte(user)) {
		http.NotFound(w, r)
		return
	}
	if len(form["name"]) != 1 || name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		w.WriteHeader(422)
		return
	}
	ctx := r.Context()
	link, err := sqlite.Transaction(ctx, e.DB, func(tx *sqlite.Tx) (string, error) {
		p := inventory.Products
		if _, err := p.Update(ctx, tx, id, edit.Version, p.Name.Set(name)); err != nil {
			return "", err
		}
		row, err := e.Attach(ctx, tx, id, Photo{edit.Key})
		if err != nil {
			return "", err
		}
		return e.Links.SignURL(row.AccessToken, time.Now().Add(5*time.Minute))
	})
	switch {
	case err == nil:
		http.Redirect(w, r, "/photos/"+link, http.StatusSeeOther)
	case report.Single(err) && errors.Is(err, record.ErrStale):
		w.WriteHeader(409)
	case report.Single(err) && errors.Is(err, fs.ErrNotExist):
		w.WriteHeader(422)
	default:
		web.Failure(w, r, err)
	}
}
