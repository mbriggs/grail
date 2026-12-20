package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
)

func TestRequestIDs(t *testing.T) {
	t.Parallel()
	var reported string
	ctx := report.WithSubscriber(t.Context(), "test", func(ctx context.Context, e report.Event) {
		reported = e.Fields["request_id"]
		if reported != RequestID(ctx) || ctx.Err() != nil {
			t.Error("report lost request identity or inherited cancellation")
		}
	})
	handler := RequestIDs(ReportErrors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Err() != context.Canceled {
			t.Error("handler lost cancellation")
		}
		Failure(w, r, errors.New("storage failed"))
	})))
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	var previous string
	for _, supplied := range []string{"", "external-uu-rid", "external-uu-rid"} {
		r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
		if supplied != "" {
			r.Header.Set("X-Request-ID", supplied)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		id := w.Result().Header.Get("X-Request-ID")
		if id == "" || id == supplied || id == previous || id != reported || RequestID(ctx) != "" {
			t.Fatalf("supplied %q, returned %q, reported %q", supplied, id, reported)
		}
		previous = id
	}
}

// Action Dispatch also sends the ID observed inside the application,
// but it accepts an external ID. TestRequestIDs pins our stricter policy.
func TestRailsRequestIDs(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "active_support"
require "action_dispatch"
require "action_controller"
header = "X-Request-Id"
app = ->(env) { [200, {}, [ActionDispatch::Request.new(env).request_id]] }
middleware = ActionDispatch::RequestId.new(app, header: header)
[nil, "external-uu-rid"].each do |given|
  env = Rack::MockRequest.env_for("/")
  env["HTTP_X_REQUEST_ID"] = given if given
  _, headers, body = middleware.call(env)
  raise unless headers[header].present? && body == [headers[header]]
  raise if given && headers[header] != given
end`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionpack/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "-e", ruby)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func TestNestedRequestIDs(t *testing.T) {
	var outer, inner string
	app, err := (App{}).Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner = RequestID(r.Context())
	}))
	if err != nil {
		t.Fatal(err)
	}
	h := RequestIDs(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outer = RequestID(r.Context())
		app.ServeHTTP(w, r)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if outer == "" || outer != inner || outer != w.Header().Get("X-Request-ID") {
		t.Fatal(outer, inner, w.Header())
	}
}
