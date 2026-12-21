package sqlite

import (
	"context"
	"crypto/sha256"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type photoEdit struct {
	Key, Filename, Current string
	Editor                 [32]byte
	Product, Version       int64
	Remote                 *storage.DirectUpload `json:",omitempty"`
}

type photoEditor struct {
	Photos
	uploads   *signed.Verifier[photoUpload]
	edits     *signed.Verifier[photoEdit]
	authorize func(*http.Request, int64) string
	bucket    *GalleryBucket
}

// Editor serves the photo form, Active Storage direct uploads and thumbnail
// links. Mount /assets/activestorage.js separately. authorize returns a
// stable editor ID for a permitted product, or an empty string to deny.
func (p Photos) Editor(secret []byte, authorize func(*http.Request, int64) string) (http.Handler, error) {
	e, err := p.newEditor(secret, authorize, "catalog.photo.attach")
	if err != nil {
		return nil, err
	}
	browser := http.NewServeMux()
	browser.HandleFunc("GET /products/{id}/photo", e.form)
	browser.HandleFunc("POST /products/{id}/photo/{version}/uploads", e.reserveUpload)
	browser.HandleFunc("POST /products/{id}/photo", e.save)
	mux := http.NewServeMux()
	mux.Handle("/products/", web.FormProtection{}.Handler(browser))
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
{{if .Current}}
<input type="hidden" name="current" value="{{.Current}}">
<figure><img src="/photos/{{.Preview}}" alt="{{.Product.ProductPhoto.Filename}}">
<figcaption>{{.Label}}</figcaption></figure>
{{end}}
<label>Caption <input name="product[photo_attributes][caption]" value="{{with .Product.ProductPhoto}}{{.Caption}}{{end}}"></label>
<label>Photo <input type="file" {{if not .Current}}required{{end}} name="photo" accept="image/png,image/jpeg"
 data-direct-upload-url="/products/{{.Product.ID}}/photo/{{.Product.LockVersion}}/uploads"
 data-checksum-algorithm="sha256"></label>
<button>Save</button>
{{if .Current}}<button name="product[photo_attributes][_destroy]" value="1">Remove photo</button>{{end}}</form>`))

func (e photoEditor) editor(w http.ResponseWriter, r *http.Request) (int64, string) {
	id, err := web.PathID(r, "id")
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
	p := inventory.Products
	product, err := record.RelationOf(p).Where(p.ID.Eq(id)).Preload(p.ProductPhoto).Take(r.Context(), sqlite.Wrap(e.DB))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	var current, preview, label string
	if row := product.ProductPhoto; row != nil {
		now := time.Now()
		current, err = e.edits.SignURL(photoEdit{Current: row.AccessToken, Editor: sha256.Sum256([]byte(user)), Product: id, Version: product.LockVersion}, now.Add(30*time.Minute))
		if err == nil {
			preview, err = e.Links.SignURL(row.AccessToken, now.Add(5*time.Minute))
		}
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		label = row.Caption
		if strings.TrimSpace(label) == "" {
			label = row.Filename
		}
	}
	if sendErr := web.Send(r.Context(), w, func(out http.ResponseWriter) error {
		out.Header().Set("Content-Type", "text/html; charset=utf-8")
		return photoForm.Execute(out, struct {
			Token, Current, Preview, Label string
			Product                        inventory.Product
		}{Product: *product, Token: web.Token(r), Current: current, Preview: preview, Label: label})
	}); sendErr != nil {
		web.Failure(w, r, sendErr)
	}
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
	//grail:ignore unbounded-request-body bounded by web.FormProtection in Editor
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
	if err != nil || len(upload.Filename) > 255 || upload.Media != "image/png" && upload.Media != "image/jpeg" {
		w.WriteHeader(422)
		return
	}
	product, err := inventory.Products.Find(r.Context(), sqlite.Wrap(e.DB), id)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if product.LockVersion != version {
		w.WriteHeader(409)
		return
	}
	edit := photoEdit{Filename: upload.Filename, Editor: sha256.Sum256([]byte(user)), Product: id, Version: version}
	if e.bucket != nil {
		e.reserveRemote(w, r, edit, upload)
		return
	}
	e.reserveLocal(w, r, edit, upload)
}
func (e photoEditor) reserveLocal(w http.ResponseWriter, r *http.Request, edit photoEdit, upload storage.DirectUpload) {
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
	edit.Key = photo.key
	link, err := e.edits.SignURL(edit, now.Add(30*time.Minute))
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
	if err != nil || !e.disk().Owns(grant.Key) {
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

type photoChanges struct {
	caption          string
	supplied, remove bool
}

// The signed grant selects the attachment. As in update_only, a nested
// ID cannot redirect a write to another product's photo.
func photoAttributes(r *http.Request, existing bool) (photoChanges, int) {
	const prefix = "product[photo_attributes]"
	const caption = prefix + "[caption]"
	form := r.PostForm
	var changes photoChanges
	if form.Has("remove") || form.Has("caption") || r.MultipartForm != nil && len(r.MultipartForm.File) != 0 {
		return changes, 422
	}
	id, err := childID(form[prefix+"[id]"])
	if err != nil {
		return changes, 422
	}
	if id != 0 && !existing {
		return changes, 409
	}
	changes.remove, err = destroyValue(form[prefix+"[_destroy]"])
	if err != nil || changes.remove && !existing {
		return changes, 422
	}
	changes.supplied = form.Has(caption)
	if changes.supplied {
		changes.caption, err = params.Scalar[string](form[caption])
		if err != nil || !changes.remove && len(changes.caption) > 1024 {
			return changes, 422
		}
	}
	return changes, 0
}

func (a photoChanges) apply(ctx context.Context, db record.Tx, edit photoEdit) error {
	f := inventory.ProductPhotos
	q := f.Where(f.ProductID.Eq(edit.Product), f.AccessToken.Eq(edit.Current))
	var n int64
	var err error
	switch {
	case a.remove:
		n, err = q.DeleteAll(ctx, db)
	case a.supplied:
		n, err = q.UpdateAll(ctx, db, f.Caption.Set(a.caption))
	default:
		n, err = q.Count(ctx, db)
	}
	if err == nil && n != 1 {
		return record.ErrStale
	}
	return err
}

func (e photoEditor) save(w http.ResponseWriter, r *http.Request) {
	id, user := e.editor(w, r)
	if user == "" {
		return
	}
	form := r.PostForm
	name, nameErr := params.Scalar[string](form["name"])
	name = strings.TrimSpace(name)
	token := form.Get("photo")
	existing := token == ""
	if existing {
		token = form.Get("current")
	}
	edit, err := e.edits.Verify(token)
	if err != nil || existing != (edit.Current != "") || len(form["photo"]) > 1 || len(form["current"]) > 1 || edit.Product != id || edit.Editor != sha256.Sum256([]byte(user)) {
		http.NotFound(w, r)
		return
	}
	attrs, status := photoAttributes(r, existing)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if nameErr != nil || name == "" {
		w.WriteHeader(422)
		return
	}
	e.savePhoto(w, r, edit, attrs, name, existing)
}
func (e photoEditor) savePhoto(w http.ResponseWriter, r *http.Request, edit photoEdit, attrs photoChanges, name string, existing bool) {
	id := edit.Product
	ctx := r.Context()
	link, err := sqlite.Transaction(ctx, e.DB, func(tx *sqlite.Tx) (string, error) {
		p := inventory.Products
		if _, err := p.Update(ctx, tx, id, edit.Version, p.Name.Set(name)); err != nil {
			return "", err
		}
		if existing {
			return "", attrs.apply(ctx, tx, edit)
		}
		row, err := e.Attach(ctx, tx, id, Photo{key: edit.Key, Filename: edit.Filename, Caption: attrs.caption})
		if err != nil {
			return "", err
		}
		return e.Links.SignURL(row.AccessToken, time.Now().Add(5*time.Minute))
	})
	switch {
	case err == nil && existing:
		http.Redirect(w, r, "/products/"+strconv.FormatInt(id, 10)+"/photo", http.StatusSeeOther)
	case err == nil:
		http.Redirect(w, r, "/photos/"+link, http.StatusSeeOther)
	case errors.Is(err, record.ErrStale):
		w.WriteHeader(409)
	case errors.Is(err, fs.ErrNotExist):
		w.WriteHeader(422)
	default:
		web.Failure(w, r, err)
	}
}

func (p Photos) newEditor(secret []byte, authorize func(*http.Request, int64) string, purpose string) (photoEditor, error) {
	uploads, err := signed.New[photoUpload]("catalog.photo.put", secret)
	if err != nil {
		return photoEditor{}, err
	}
	edits, err := signed.New[photoEdit](purpose, secret)
	return photoEditor{Photos: p, uploads: uploads, edits: edits, authorize: authorize}, err
}

func childID(raw []string) (int64, error) {
	if len(raw) == 0 || len(raw) == 1 && raw[0] == "" {
		return 0, nil
	}
	id, err := params.Scalar[int64](raw)
	if err != nil || id < 1 {
		return 0, record.ErrStale
	}
	return id, nil
}

func destroyValue(raw []string) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	var remove bool
	var err error
	if len(raw) == 1 {
		remove, err = params.Scalar[bool](raw)
	} else {
		remove, err = params.Checkbox(raw)
	}
	if err != nil {
		return false, record.ErrStale
	}
	return remove, nil
}
