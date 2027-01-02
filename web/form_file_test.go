package web_test

import (
	"bytes"
	"context"
	"html/template"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

type photoController struct{ web.Controller }

const photoView web.View[*photoController, web.Form[builderReview]] = "reviews/photo"

func (c *photoController) form(r *http.Request) (web.Form[builderReview], *multipart.FileHeader) {
	f, _ := builderFields(web.Paths("/reviews").Form(0), builderReview{}, r)
	photo := f.File("photo", "Photo", 1024)
	return f, photo
}

func (c *photoController) New(context.Context) (web.Response, error) {
	f, _ := c.form(nil)
	return web.Render(c, photoView, f, 200), nil
}

func (c *photoController) Create(context.Context) (web.Response, error) {
	f, photo := c.form(c.Request)
	if !f.OK() {
		return web.Render(c, photoView, f, 422), nil
	}
	if photo == nil {
		return web.RenderText("none", 200), nil
	}
	data, err := web.ReadUpload(photo)
	return web.RenderText(photo.Filename+"="+string(data), 200), err
}

type filePart struct{ field, name, body string }

func TestFormFile(t *testing.T) {
	t.Parallel()
	views, err := web.LoadViews(fstest.MapFS{"reviews/photo.html.grail": {Data: []byte(`{% FormWith(data) do |f| %}{{ f.Rows() }}{% end %}`)}}, photoView)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("reviews", "id", web.BindActions(photoController{web.Controller{Views: views}}, web.Methods[*photoController]{
		New: (*photoController).New, Create: (*photoController).Create,
	}))
	handler, err := web.App{}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "http://shop.example")
	page := client.Get("/reviews/new", 200).Body.String()
	contains(t, page, `enctype="multipart/form-data"`, `<label for="review-photo">Photo</label>`, `<input type="file" name="review[photo]" id="review-photo">`)

	if sample := webtest.ExampleValues(t, client.Get("/reviews/new", 200), "review"); sample.Has("review[photo]") {
		t.Error("invented a file", sample)
	}
	fields := url.Values{
		"authenticity_token": {client.GetToken("/reviews/new")}, "review[author]": {"Ana"}, "review[body]": {"x"},
		"review[category_id]": {"1"}, "review[rating]": {"1"}, "review[public]": {"0"},
	}
	send := func(status int, parts ...filePart) string {
		t.Helper()
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		for name, values := range fields {
			for _, value := range values {
				if err := w.WriteField(name, value); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, part := range parts {
			out, err := w.CreateFormFile(part.field, part.name)
			if err == nil {
				_, err = out.Write([]byte(part.body))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/reviews", &body)
		r.Header.Set("Content-Type", w.FormDataContentType())
		return client.Do(r, status).Body.String()
	}
	const photo = "review[photo]"
	if got := send(200, filePart{photo, "a.png", "pixels"}); got != "a.png=pixels" {
		t.Error(got)
	}
	// A browser sends an empty part for a file input that was left alone.
	for _, parts := range [][]filePart{nil, {{photo, "", ""}}} {
		if got := send(200, parts...); got != "none" {
			t.Error(got)
		}
	}
	for want, parts := range map[string][]filePart{
		"Choose a file of 1 KB or less.":              {{photo, "a.png", strings.Repeat("x", 1025)}},
		"Choose only one file.":                       {{photo, "a.png", "x"}, {photo, "b.png", "x"}},
		"Choose one file.":                            {{photo + "[0]", "a.png", "x"}},
		"Expected a text value.":                      {{"review[author]", "a.png", "x"}},
		"The file didn&#39;t arrive. Choose it again": nil,
	} {
		if parts == nil {
			fields.Set(photo, "a.png")
		}
		page := send(422, parts...)
		fields.Del(photo)
		if !strings.Contains(page, want) {
			t.Errorf("missing %q in %s", want, page)
		}
		if strings.Contains(page, "a.png") {
			t.Error("echoed the filename", page)
		}
	}
	// A form sent without multipart carries only the file's name.
	fields.Set(photo, "a.png")
	contains(t, client.Post("/reviews", fields, 422).Body.String(), `id="review-photo-error"`, `aria-invalid="true"`)
	fields.Del(photo)
	client.Post("/reviews", fields, 200)
}

func TestFormFileControls(t *testing.T) {
	t.Parallel()
	f, _ := builderFields(web.Paths("/reviews").Form(0), builderReview{}, nil)
	f.File("photo", "Photo", 1)
	if err := f.Select(model.Field[builderReview, string]("photo"), nil); err == nil {
		t.Error("made a file a select")
	}
	b := new(photoController).RequestHelpers()
	for name, write := range map[string]func(web.FormBuilder) (template.HTML, error){
		"select": func(b web.FormBuilder) (template.HTML, error) { return b.Select("photo", nil) },
		"radio":  func(b web.FormBuilder) (template.HTML, error) { return b.RadioButton("photo", "x") },
		"value": func(b web.FormBuilder) (template.HTML, error) {
			return b.Control("photo", web.InputOptions{Value: "x"})
		},
		"unknown": func(b web.FormBuilder) (template.HTML, error) { return b.Control("nope") },
		"many": func(b web.FormBuilder) (template.HTML, error) {
			return b.FileField("photo", web.FileOptions{Multiple: true})
		},
	} {
		if _, err := b.FieldsForBlock(f, web.FieldsOptions{}, write); err == nil {
			t.Error("accepted", name)
		}
	}
}

func TestFormFileDeclaration(t *testing.T) {
	t.Parallel()
	for name, declare := range map[string]func(*web.Form[builderReview]){
		"no form":   func(*web.Form[builderReview]) { new(web.Form[builderReview]).File("photo", "Photo", 1) },
		"no name":   func(f *web.Form[builderReview]) { f.File("", "Photo", 1) },
		"no label":  func(f *web.Form[builderReview]) { f.File("photo", "", 1) },
		"no limit":  func(f *web.Form[builderReview]) { f.File("photo", "Photo", 0) },
		"duplicate": func(f *web.Form[builderReview]) { f.File("author", "Author", 1) },
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := builderFields(web.Paths("/reviews").Form(0), builderReview{}, nil)
			defer func() {
				if recover() == nil {
					t.Error("accepted")
				}
			}()
			declare(&f)
		})
	}
}

func TestFormAddError(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	r.PostForm = url.Values{"builder_review[author]": {"Ada"}}
	f, _ := builderFields(web.Paths("/reviews").Form(0), builderReview{}, r)
	f.File("photo", "Photo", 1024)
	f.AddErrors(model.Errors[builderReview]{})
	before := len(f.Issues)
	f.AddError("photo", "Choose a PNG or JPEG.")
	f.AddErrors(model.Errors[builderReview]{})
	field, err := f.Field("photo")
	if err != nil || f.OK() || field.Error != "Choose a PNG or JPEG." || len(f.Issues) != before+1 {
		t.Error(field, f.Issues, err)
	}
	for _, bad := range [][2]string{{"foto", "Wrong."}, {"", "Wrong."}, {"photo", ""}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted %q", bad)
				}
			}()
			f.AddError(bad[0], bad[1])
		}()
	}
}
