package autocomplete_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/controllers/autocomplete"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPickerFormats(t *testing.T) {
	base := controllertest.New(t)
	token, err := accounts.SetUp(t.Context(), base.DB, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	autocomplete.Register(web.NewRoutes(mux), base)
	client := webtest.New(t, mux, "http://campfire.example")
	const path = "/autocompletable/users"
	client.Get(path+".json", 302)
	client.SetSession(controllers.SessionCookie, token)

	query := "?filter=ada&query=ignored"
	if body := client.Get(path+query, 200).Body.String(); !strings.HasPrefix(strings.TrimSpace(body), "<lexxy-prompt-item ") {
		t.Fatal("expected a mention fragment")
	}
	get := func(url, accept string) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		r.Header.Set("Accept", accept)
		w := client.Do(r, 200)
		if w.Header().Get("X-Total-Count") != "1" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatal(w.Header())
		}
		return w.Body.String()
	}
	if get(path+".json"+query, "text/html") != get(path+query, "application/json") {
		t.Fatal("explicit and negotiated JSON differ")
	}
}
