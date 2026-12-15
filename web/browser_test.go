package web_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"grail/model"
	"grail/web"
)

func TestBrowserFormAcrossTabs(t *testing.T) {
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		t.Skip("set GRAIL_PLAYWRIGHT to run the cross-site form check")
	}
	app := httptest.NewServer(web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.Header().Set("X-Observed-Site", r.Header.Get("Sec-Fetch-Site"))
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<form method="post"><input name="authenticity_token" value="%s"><button>Save</button></form>`, web.Token(r))
	})))
	defer app.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "node", "testdata/forms.mjs", app.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestBrowserTextArea(t *testing.T) {
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		t.Skip("set GRAIL_PLAYWRIGHT for the multiline editor")
	}
	pages := web.Templates()
	app := httptest.NewServer(web.Forms(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, body := noteForm("\noriginal", r.PostForm)
		status := http.StatusOK
		if r.Method == http.MethodPatch {
			var issues model.Errors[note]
			if body != "corrected\r\ntext" {
				issues.Add(noteBody, "Try again.")
			}
			if !f.Valid(issues) {
				status = http.StatusUnprocessableEntity
			} else {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintf(w, `<form method="post" action="%s">`, f.Action)
		if err := pages.ExecuteTemplate(w, "csrf", struct{ Token string }{web.Token(r)}); err != nil {
			t.Error(err)
		}
		if err := pages.ExecuteTemplate(w, "fields", f); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, "<button>Save</button></form>")
	})))
	defer app.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "node", "testdata/textarea.mjs", app.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
