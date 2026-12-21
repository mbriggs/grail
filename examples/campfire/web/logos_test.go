package web_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"golang.org/x/image/bmp"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web/webtest"
)

func bitmap(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := bmp.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAccountLogo(t *testing.T) {
	t.Setenv("SUPPORT_EMAIL", "")
	t.Setenv("RESET_KEY", "")
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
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
		cfg, decodeConfigErr := png.DecodeConfig(w.Body)
		if decodeConfigErr != nil || cfg.Width != size || cfg.Height != size {
			t.Fatal(cfg, decodeConfigErr)
		}
		req := httptest.NewRequestWithContext(t.Context(), "GET", path+suffix, nil)
		req.Header.Set("If-None-Match", h.Get("ETag"))
		if guest.Do(req, 304).Body.Len() != 0 {
			t.Fatal("304 body")
		}
		return h.Get("ETag")
	}
	manifest := func(name, version string) {
		t.Helper()
		w := guest.Get("/webmanifest.json", 200)
		var m struct {
			Name, Display, Scope string
			Icons                []struct{ Src, Sizes, Purpose string }
			Shortcuts            []struct{ URL string }
			Screenshots          []struct{ Src string }
		}
		if decodeErr := json.Unmarshal(w.Body.Bytes(), &m); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		if w.Header().Get("Set-Cookie") != "" || m.Name != name || m.Display != "standalone" || m.Scope != "/" ||
			len(m.Icons) != 3 || m.Icons[0].Src != path+"?size=small&v="+version || m.Icons[0].Sizes != "192x192" ||
			m.Icons[1].Src != path+"?v="+version || m.Icons[2].Src != m.Icons[1].Src || m.Icons[2].Purpose != "maskable" ||
			len(m.Shortcuts) != 2 || m.Shortcuts[0].URL != "/rooms/opens/new" || m.Shortcuts[1].URL != "/users/me/profile" || len(m.Screenshots) != 3 {
			t.Fatal(m, w.Header())
		}
		for _, shot := range m.Screenshots {
			cfg, decodeConfigErr := png.DecodeConfig(guest.Get(shot.Src, 200).Body)
			if decodeConfigErr != nil || cfg.Width != 1080 || cfg.Height != 2400 {
				t.Fatal(shot.Src, cfg, decodeConfigErr)
			}
		}
	}
	manifest("Campfire", "")
	stock, small := logo("", 512), logo("?size=small", 192)
	token, err := accounts.SetUp(t.Context(), records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	admin := signedIn(t, app, token)
	member := guest.NewSession()
	member.SetSession(controllers.SessionCookie, signInForTest(t, db))
	fields := func(client *webtest.Session, method string) url.Values {
		return url.Values{"authenticity_token": {client.GetToken("/users/me/profile")}, "_method": {method}}
	}
	icons := func(body, version string) {
		t.Helper()
		for _, meta := range []string{
			`name="apple-mobile-web-app-capable" content="yes"`,
			`name="mobile-web-app-capable" content="yes"`,
			`name="view-transition" content="same-origin"`,
		} {
			if !strings.Contains(body, "<meta "+meta+">") {
				t.Errorf("missing %s", meta)
			}
		}
		for _, rel := range []string{"icon", "apple-touch-icon"} {
			if !strings.Contains(body, `rel="`+rel+`" href="/account/logo?v=`+version+`"`) {
				t.Fatalf("missing %s for logo version %q", rel, version)
			}
		}
	}
	roomLogo := func(version string) {
		t.Helper()
		body := admin.Get("/rooms/1", 200).Body.String()
		icons(body, version)
		icons(admin.Get("/account/edit", 200).Body.String(), version)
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
	original := image.NewGray(image.Rect(0, 0, 640, 640))
	for i := range original.Pix {
		original.Pix[i] = byte((i % 640) * 19 & 0xff)
	}
	if encodeErr := jpeg.Encode(&jpg, original, nil); encodeErr != nil {
		t.Fatal(encodeErr)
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
	if got := guest.Get(path+"?size=small", 200).Body.Bytes(); !bytes.Equal(got, storage.Thumbnail(jpg.Bytes(), 192, 192)) {
		t.Fatal("small logo was not resized from the original")
	}
	brand, err := accounts.SignInPage(t.Context(), records)
	if err != nil || brand.LogoVersion == "" {
		t.Fatal(brand, err)
	}
	roomLogo(brand.LogoVersion)
	const name = `Ada's "Chats" & Co`
	if _, execErr := db.ExecContext(t.Context(), "UPDATE accounts SET name=?", name); execErr != nil {
		t.Fatal(execErr)
	}
	manifest(name, brand.LogoVersion)
	login := guest.Get("/session/new", 200).Body.String()
	icons(login, brand.LogoVersion)
	if !strings.Contains(login, `src="/account/logo?v=`+brand.LogoVersion+`"`) ||
		strings.Contains(login, "ada@example.org") || strings.Contains(login, "mailto:") ||
		strings.Contains(login, "/session/password_resets") {
		t.Fatal("wrong logo or unexpected contact or recovery link on sign-in page")
	}
	if custom == stock || small == logo("?size=small", 192) {
		t.Fatal("stock logo remained")
	}
	// Every representation must keep a version token in a single query value.
	const version = "brand+1&size=other"
	if _, execErr := db.ExecContext(t.Context(), "UPDATE logos SET version=?", version); execErr != nil {
		t.Fatal(execErr)
	}
	manifest(name, url.QueryEscape(version))
	roomLogo(url.QueryEscape(version))
	member.Post(path, fields(member, "DELETE"), 403)
	oversized, err := os.ReadFile("testdata/oversized.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{oversized, bitmap(t), []byte("invalid"), make([]byte, 1<<20+1)} {
		photo.Data = data
		admin.Do(webtest.Multipart(t, "/account", fields(admin, "PATCH"), photo), 302)
		if !strings.Contains(admin.Get("/account/edit", 200).Body.String(), "Logo is too large") || logo("", 512) != custom {
			t.Fatal("invalid replacement")
		}
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE logos SET small=x'00'"); err != nil {
		t.Fatal(err)
	}
	if logo("?size=small", 192) != small || logo("", 512) != custom {
		t.Fatal("expected stock fallback only for the unreadable size")
	}
	admin.Post(path, fields(admin, "DELETE"), 302)
	roomLogo("")
	if logo("", 512) != stock || logo("?size=small", 192) != small {
		t.Fatal("stock logo not restored")
	}
}
