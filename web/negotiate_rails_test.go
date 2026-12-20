package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

// Compare both Action Dispatch profiles. Each column pins its own behavior,
// including intentional differences when Rails aliases or drops precision.
var mimeCases = []struct {
	accept, grail, strict, legacy string
}{
	{"application/json", JSON, JSON, JSON},
	{"text/*;q=0.4,application/json;q=0.8", JSON, JSON, JSON},
	{"image/png", "", "", ""},
	{"application/json, */*;q=0.1", JSON, JSON, HTML},
	{"*/*, application/json", JSON, JSON, HTML},
	{"application/json;q=0", "", JSON, JSON},
	{"text/html;q=0, */*;q=1", JSON, HTML, HTML},
	{"text/html;q=0.501,application/json;q=0.509", JSON, HTML, HTML},
	{"text/xml", "", "application/xml", "application/xml"},
	{"application/*", JSON, HTML, HTML},
	{"", "", HTML, HTML},
}

func TestNegotiatedFormats(t *testing.T) {
	for _, tc := range mimeCases {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.Header.Set("Accept", tc.accept)
		if got := Negotiate(r, HTML, JSON, "application/xml"); got != tc.grail {
			t.Errorf("%q: got %q, want %q", tc.accept, got, tc.grail)
		}
	}
}

func TestRoutedFormats(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /up.json", Health)
	for _, pattern := range []string{"GET /people/{id}", "GET /files/{id}"} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Accept")
			w.Header().Set("Content-Type", Negotiate(r, HTML, JSON))
			w.Header().Set("X-Test-ID", r.PathValue("id"))
		})
	}
	for _, tc := range []struct{ path, accept, id, media, vary string }{
		{"/up.json", HTML, "", JSON, ""},
		{"/people/a.b", JSON, "a.b", JSON, "Accept"},
		{"/files/a.json", HTML, "a.json", HTML, "Accept"},
		// Rails falls back to the extension here, even with format: false.
		{"/files/a.json", "", "a.json", HTML, "Accept"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil)
		if tc.accept != "" {
			r.Header.Set("Accept", tc.accept)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		h := w.Header()
		if w.Code != http.StatusOK || h.Get("X-Test-ID") != tc.id || h.Get("Content-Type") != tc.media || h.Get("Vary") != tc.vary {
			t.Errorf("%s Accept %q: got %d %v", tc.path, tc.accept, w.Code, h)
		}
	}
}

func TestRailsNegotiatedFormats(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "active_support"
require "action_dispatch"
require "action_controller"
require "json"
class VaryController < ActionController::Base
  def index
    response.headers["Vary"] = request.headers["X-Existing"]
    render plain: "ok"
  end
end
["Origin", "Origin, aCCept", "*"].each do |existing|
  env = Rack::MockRequest.env_for("/", "HTTP_ACCEPT" => "text/plain", "HTTP_X_EXISTING" => existing)
  status, headers, body = VaryController.action(:index).call(env)
  body.close if body.respond_to?(:close)
  vary = headers["vary"].downcase.split(",").map(&:strip)
  expected = existing == "*" ? ["*"] : ["origin", "accept", "x-requested-with"]
  raise "unexpected Vary: #{vary.inspect}" unless status == 200 && vary == expected
end
offers = [Mime[:html], Mime[:json], Mime[:xml]]
puts JSON.generate(JSON.parse(STDIN.read).map do |header|
  [true, false].map do |strict|
    ActionDispatch::Http::MimeNegotiation.strict_accept_header = strict
    request = ActionDispatch::Request.new(Rack::MockRequest.env_for("/", "HTTP_ACCEPT" => header))
    raise unless request.should_apply_vary_header?
    request.negotiate_mime(offers).to_s
  end
end)
routes = ActionDispatch::Routing::RouteSet.new
probe = lambda do |env|
  request = ActionDispatch::Request.new(env)
  result = [request.path_parameters[:id], request.negotiate_mime(offers).to_s, request.should_apply_vary_header?]
  [200, {"content-type" => "application/json"}, [JSON.generate(result)]]
end
routes.draw do
  get "/up", to: probe
  get "/people/:id", to: probe, format: false, constraints: { id: /[^\/]+/ }
  get "/files/:id", to: probe, format: false, constraints: { id: /[^\/]+/ }
end
[
  ["/up.json", "text/html", [nil, "application/json", false]],
  ["/people/a.b", "application/json", ["a.b", "application/json", true]],
  ["/files/a.json", "text/html", ["a.json", "text/html", true]],
  ["/files/a.json", nil, ["a.json", "application/json", true]]
].each do |path, header, expected|
  env = Rack::MockRequest.env_for(path)
  env["HTTP_ACCEPT"] = header if header
  actual = JSON.parse(routes.call(env).last.first)
  raise "#{path} expected #{expected.inspect}, got #{actual.inspect}" unless actual == expected
end
`
	var headers []string
	for _, tc := range mimeCases {
		headers = append(headers, tc.accept)
	}
	data, err := json.Marshal(headers)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionpack/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "-e", ruby)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	var got [][2]string
	if err := json.Unmarshal(out, &got); err != nil || len(got) != len(mimeCases) {
		t.Fatal(err, string(out))
	}
	for i, tc := range mimeCases {
		if got[i] != [2]string{tc.strict, tc.legacy} {
			t.Errorf("%q Rails strict/legacy: got %q, want %q/%q", tc.accept, got[i], tc.strict, tc.legacy)
		}
	}
}
