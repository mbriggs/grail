package web_test

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"example.com/shop/domain"
	shop "example.com/shop/web"
	"example.com/shop/web/controllers"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web/webtest"
)

func checkPortrait(t *testing.T, base controllers.ApplicationController, email string, id int64) {
	dir := t.TempDir()
	t.Setenv("PORTRAIT_DIR", dir)
	root, err := os.OpenRoot(dir)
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
	client.Post("/session", url.Values{"email_address": {email}, "password": {"changed password"}, "authenticity_token": {client.GetToken("/session/new")}}, 303)
	client.Get("/portrait", 404)
	var raw bytes.Buffer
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
	token := client.GetToken("/session")
	client.Post("/portrait", url.Values{"authenticity_token": {token}, "text": {strings.Repeat("x", 64<<10)}}, 413)
	upload := func(data []byte, status int) {
		t.Helper()
		r := webtest.Multipart(t, "/portrait", url.Values{"authenticity_token": {token}},
			webtest.File{Field: "portrait", Name: "portrait.png", Data: data})
		client.Do(r, status)
	}
	upload(raw.Bytes(), 303)
	upload([]byte("not a PNG"), 422)
	upload(make([]byte, (1<<20)+1), 400)
	upload(make([]byte, (1<<20)+(64<<10)), 413)
	newSession().Get("/portrait?small", 302)
	if !bytes.Equal(client.Get("/portrait", 200).Body.Bytes(), raw.Bytes()) {
		t.Fatal("changed upload")
	}
	size, err := png.DecodeConfig(client.Get("/portrait?small", 200).Body)
	check(err)
	if size.Width != 256 || size.Height != 128 {
		t.Fatal(size)
	}
	account, err := domain.Users.Find(t.Context(), base.Records(), id)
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
			owner, err := domain.Users.Find(t.Context(), base.Records(), id)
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
	check(root.Remove(key + "/small.png"))
	client.Get("/portrait?small", 404)
	client.Get("/portrait", 200)
	check(root.Remove(key + "/original"))
	client.Get("/portrait", 404)
	account.PhotoKey = nil
	_, err = domain.Users.Save(t.Context(), base.Records(), account)
	check(err)
	sweep()
	client.Get("/portrait", 404)
	if _, err := root.Stat(key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("orphan", err)
	}
}
