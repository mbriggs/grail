package web_test

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestAccountLogo(t *testing.T) {
	t.Setenv("SUPPORT_EMAIL", "")
	t.Setenv("RESET_KEY", "")
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	const path = "/account/logo"
	guest := webtest.New(t, app, origin)
	logo := func(suffix string, size int) string {
		t.Helper()
		w := guest.Get(path+suffix, 200)
		h := w.Header()
		if h.Get("Set-Cookie") != "" || h.Get("Cache-Control") != "public, max-age=300, stale-while-revalidate=604800" || h.Get("Content-Type") != "image/png" || h.Get("ETag") == "" {
			t.Fatal(h)
		}
		cfg, err := png.DecodeConfig(w.Body)
		if err != nil || cfg.Width != size || cfg.Height != size {
			t.Fatal(cfg, err)
		}
		req := httptest.NewRequest("GET", path+suffix, nil)
		req.Header.Set("If-None-Match", h.Get("ETag"))
		if guest.Do(req, 304).Body.Len() != 0 {
			t.Fatal("304 body")
		}
		return h.Get("ETag")
	}
	stock, small := logo("", 512), logo("?size=small", 192)
	token, err := domain.SetUp(t.Context(), db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	admin := signedIn(t, app, token)
	member := webtest.New(t, app, origin)
	member.SetCookie(signInForTest(t, db))
	fields := func(client *webtest.Session, method string) url.Values {
		return url.Values{"authenticity_token": {webtest.Token(t, client.Get("/users/me/profile", 200))}, "_method": {method}}
	}
	roomLogo := func(version string) {
		t.Helper()
		body := admin.Get("/rooms/1", 200).Body.String()
		if version == "" {
			if strings.Contains(body, `alt="Account logo"`) {
				t.Fatal("room shows a placeholder for an absent logo")
			}
		} else if !strings.Contains(body, `src="/account/logo?size=small&amp;v=`+version+`"`) {
			t.Fatal("room missing the current small account logo")
		}
	}
	roomLogo("")
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 640, 640)), nil); err != nil {
		t.Fatal(err)
	}
	photo := webtest.File{Field: "account[logo]", Name: "logo.jpg", Data: jpg.Bytes()}
	member.Do(webtest.Multipart(t, "/account", fields(member, "PATCH"), photo), 403)
	mixed := fields(admin, "PATCH")
	mixed.Set("account[name]", "Ignored")
	admin.Do(webtest.Multipart(t, "/account", mixed, photo), 400)
	admin.Do(webtest.Multipart(t, "/account", fields(admin, "PATCH"), photo, photo), 302)
	if logo("", 512) != stock {
		t.Fatal("published ambiguous logo")
	}
	admin.Do(webtest.Multipart(t, "/account", fields(admin, "PATCH"), photo), 302)
	custom := logo("", 512)
	brand, err := domain.SignInPage(t.Context(), db)
	if err != nil || brand.LogoVersion == "" {
		t.Fatal(brand, err)
	}
	roomLogo(brand.LogoVersion)
	login := guest.Get("/session/new", 200).Body.String()
	if !strings.Contains(login, `src="/account/logo?v=`+brand.LogoVersion+`"`) ||
		strings.Contains(login, "ada@example.org") || strings.Contains(login, "mailto:") ||
		strings.Contains(login, "/session/password_resets") {
		t.Fatal("wrong logo or unexpected contact or recovery link on sign-in page")
	}
	if custom == stock || small == logo("?size=small", 192) {
		t.Fatal("stock logo remained")
	}
	member.Post(path, fields(member, "DELETE"), 403)
	oversized, err := os.ReadFile("testdata/oversized.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{oversized, []byte("invalid"), make([]byte, 1<<20+1)} {
		photo.Data = data
		admin.Do(webtest.Multipart(t, "/account", fields(admin, "PATCH"), photo), 302)
		if !strings.Contains(admin.Get("/account/edit", 200).Body.String(), "Logo is too large") || logo("", 512) != custom {
			t.Fatal("invalid replacement")
		}
	}
	admin.Post(path, fields(admin, "DELETE"), 302)
	roomLogo("")
	if logo("", 512) != stock || logo("?size=small", 192) != small {
		t.Fatal("stock logo not restored")
	}
}
