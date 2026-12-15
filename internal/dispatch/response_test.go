package dispatch_test

import (
	"bytes"
	"html/template"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"grail/internal/dispatch"
	"grail/web"
)

func TestPrivateResponse(t *testing.T) {
	store, err := web.NewFlashStore[string]("notice", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	issue := httptest.NewRecorder()
	var notice web.FlashMessages[string]
	notice.Set("notice", "Tea & coffee")
	if err := store.Commit(issue, httptest.NewRequest("POST", "/", nil), &notice); err != nil {
		t.Fatal(err)
	}
	cookie := issue.Result().Cookies()[0]
	serve := func(source, tag string, flash bool, status int, body string) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/products/1", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		if flash {
			r.AddCookie(cookie)
		}
		page := template.Must(template.New("show").Parse(source))
		w := httptest.NewRecorder()
		w.Header().Add("Vary", "Accept")
		err := dispatch.Send(r.Context(), w, func(out http.ResponseWriter) error {
			messages := store.Load(r)
			value, _ := messages.Get("notice")
			if err := store.Commit(out, r, messages); err != nil {
				return err
			}
			var b bytes.Buffer
			if err := page.Execute(&b, value); err != nil {
				return err
			}
			out.Header().Add("Vary", "Turbo-Frame")
			web.ServePrivate(out, r, web.HTML, b.Bytes())
			return nil
		})
		got := w.Header().Get("ETag")
		if err != nil || w.Code != status || w.Body.String() != body || got == "" || !slices.Equal(w.Header().Values("Vary"), []string{"Accept", "Turbo-Frame"}) {
			t.Fatalf("got %v %d %q %v", err, w.Code, w.Body.String(), w.Header())
		}
		cookies := w.Result().Cookies()
		if flash && (len(cookies) != 1 || cookies[0].MaxAge >= 0) || !flash && len(cookies) != 0 {
			t.Fatal("wrong notice lifetime")
		}
		return got
	}
	const first = "Item {{.}}"
	base := serve(first, "", false, 200, "Item ")
	serve(first, base, false, 304, "")
	withNotice := serve(first, base, true, 200, "Item Tea &amp; coffee")
	serve(first, withNotice, true, 304, "")
	serve(first, withNotice, false, 200, "Item ")
	serve("Product {{.}}", base, false, 200, "Product ")
}
