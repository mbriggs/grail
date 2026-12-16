package web_test

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"example.com/shop/domain"
	shop "example.com/shop/web"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web/webtest"
)

func checkPortrait(t *testing.T, base shop.ApplicationController, email string, id int64) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("private", 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot("private")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	disk := storage.Disk{Root: root}
	handler, err := shop.Routes(base.DB)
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
	account, err := domain.Users.Find(t.Context(), base.DB, id)
	check(err)
	if account.PhotoKey == nil {
		t.Fatal("missing portrait key")
	}
	key := *account.PhotoKey
	if key == "" {
		t.Fatal("missing portrait for signed-in user")
	}
	sweep := func() {
		check(disk.Sweep(time.Now().Add(time.Hour), func(k string) error {
			owner, err := domain.Users.Find(t.Context(), base.DB, id)
			if err != nil {
				return err
			}
			if owner.PhotoKey != nil && *owner.PhotoKey == k {
				return nil
			}
			return root.RemoveAll(k)
		}))
	}
	sweep()
	client.Get("/portrait", 200)
	account.PhotoKey = nil
	_, err = domain.Users.Save(t.Context(), base.DB, account)
	check(err)
	sweep()
	client.Get("/portrait", 404)
	if _, err := root.Stat(key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("orphan", err)
	}
}
