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
