package web_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"

	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"example.com/shop/photos"
	shop "example.com/shop/web"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

// The fixture runs requests serially. The shop owns the account-to-key link.
type portraits struct {
	shop.ApplicationController
	disk storage.Disk
	keys map[int64]string
}

func (c *portraits) Create(context.Context) (web.Response, error) {
	const limit = 1 << 20
	part, ok := web.SingleFile(c.Request, "portrait", limit)
	if !ok || part == nil {
		return nil, errors.New("missing portrait")
	}
	file, err := part.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	key, err := photos.Store(c.disk, file)
	if err != nil {
		return nil, err
	}
	c.keys[c.UserID] = key
	return c.Redirect("/portrait"), nil
}

func (c *portraits) Show(context.Context) (web.Response, error) {
	key := c.keys[c.UserID]
	if key == "" {
		return func(w http.ResponseWriter) error { http.NotFound(w, c.Request); return nil }, nil
	}
	return func(w http.ResponseWriter) error {
		name := "original"
		if c.Request.URL.Query().Has("small") {
			name = "small.png"
		}
		f, err := c.disk.Root.Open(key + "/" + name)
		if err != nil {
			return err
		}
		defer f.Close()
		if name == "original" {
			storage.ServeDownload(w, c.Request, "portrait.png", f)
		} else {
			storage.ServePNG(w, c.Request, f)
		}
		return nil
	}, nil
}

func checkPortrait(t *testing.T, base shop.ApplicationController, email string, id int64) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	p := portraits{base, storage.Disk{Root: root}, map[int64]string{}}
	handler, err := shop.Routes(base.DB, func(mux *http.ServeMux) {
		web.NewRoutes(mux).Resource("portrait", web.BindActions(p, web.Methods[*portraits]{
			Create: (*portraits).Create, Show: (*portraits).Show,
		}))
	})
	if err != nil {
		t.Fatal(err)
	}
	newSession := func() *webtest.Session { return webtest.New(t, handler, "https://shop.example") }
	client := newSession()
	client.Get("/portrait", 302)
	client.Post("/session", url.Values{"email_address": {email}, "password": {"changed password"}, "authenticity_token": {webtest.Token(t, client.Get("/session/new", 200))}}, 303)
	client.Get("/portrait", 404)
	var buf, raw bytes.Buffer
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Exercise a real image larger than the default 64 KiB form budget.
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	check(encoder.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 480, 240))))
	if raw.Len() <= 64<<10 || raw.Len() > 1<<20 {
		t.Fatal("unexpected portrait size", raw.Len())
	}
	form := multipart.NewWriter(&buf)
	check(form.WriteField("authenticity_token", webtest.Token(t, client.Get("/session", 200))))
	part, err := form.CreateFormFile("portrait", "portrait.png")
	check(err)
	_, err = part.Write(raw.Bytes())
	check(err)
	check(form.Close())
	req := httptest.NewRequest("POST", "/portrait", &buf)
	req.Header.Set("Content-Type", form.FormDataContentType())
	client.Do(req, 303)
	newSession().Get("/portrait?small", 302)
	if !bytes.Equal(client.Get("/portrait", 200).Body.Bytes(), raw.Bytes()) {
		t.Fatal("changed upload")
	}
	size, err := png.DecodeConfig(client.Get("/portrait?small", 200).Body)
	check(err)
	if size.Width != 256 || size.Height != 128 {
		t.Fatal(size)
	}
	key := p.keys[id]
	if key == "" {
		t.Fatal("missing portrait for signed-in user")
	}
	sweep := func() {
		check(p.disk.Sweep(time.Now().Add(time.Hour), func(k string) error {
			if p.keys[id] == k {
				return nil
			}
			return root.RemoveAll(k)
		}))
	}
	sweep()
	client.Get("/portrait", 200)
	delete(p.keys, id)
	sweep()
	client.Get("/portrait", 404)
	if _, err := root.Stat(key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("orphan", err)
	}
}
