package web_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
)

// grail:cross runs this comparison in all three browser engines.
func TestBrowserFormAcrossTabs(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	app := httptest.NewServer(web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.Header().Set("X-Observed-Site", r.Header.Get("Sec-Fetch-Site"))
		w.Header().Set("Content-Type", "text/html")
		testcases.WriteString(t, w, fmt.Sprintf(`<form method="post"><input name="authenticity_token" value="%s"><button>Save</button></form>`, web.Token(r)))
	})))
	defer app.Close()
	runFormBrowser(t, "forms", app.URL)
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserTextArea(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")

	app := httptest.NewServer(web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		testcases.WriteString(t, w, fmt.Sprintf(`<form method="post" action="%s">`, f.Action))
		if err := tokenField(w, web.Token(r)); err != nil {
			t.Error(err)
		}
		if err := renderFields(w, f, true); err != nil {
			t.Error(err)
		}
		testcases.WriteString(t, w, "<button>Save</button></form>")
	})))
	defer app.Close()
	runFormBrowser(t, "textarea", app.URL)
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserTaggedEdit(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	type item struct {
		Quantity int32 `db:"quantity" form:"quantity" label:"Quantity"`
		Active   bool  `db:"active" form:"active" label:"Active"`
	}
	bind := web.RecordForm[item, item]("item")
	old := item{Quantity: 4}
	app := httptest.NewServer(web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var submission *http.Request
		if r.Method == http.MethodPatch {
			submission = r
		}
		form, next := bind(web.Paths("/items").Form(2), old, submission)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if !form.Valid(model.Errors[item]{}) {
			if old != (item{Quantity: 4}) {
				t.Errorf("rejected edit changed item to %+v", old)
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
		} else if submission != nil {
			testcases.WriteString(t, w, fmt.Sprintf("<output>%d %t</output>", next.Quantity, next.Active))
			return
		}
		testcases.WriteString(t, w, fmt.Sprintf(`<form method="post" action="%s" enctype="multipart/form-data">`, form.Action))
		if err := tokenField(w, web.Token(r)); err != nil {
			t.Error(err)
		}
		if err := renderFields(w, form, true); err != nil {
			t.Error(err)
		}
		testcases.WriteString(t, w, "<button>Save</button></form>")
	})))
	defer app.Close()
	runFormBrowser(t, "tagged-edit", app.URL)
}

func runFormBrowser(t *testing.T, script, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := testcases.Node(ctx, "testdata/"+script+".mjs", url).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
