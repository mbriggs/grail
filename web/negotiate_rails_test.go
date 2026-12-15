package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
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
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept", tc.accept)
		if got := Negotiate(r, HTML, JSON, "application/xml"); got != tc.grail {
			t.Errorf("%q: got %q, want %q", tc.accept, got, tc.grail)
		}
	}
}

func TestRailsNegotiatedFormats(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for live Action Dispatch negotiation")
	}
	const ruby = `
require "active_support"
require "action_dispatch"
require "action_controller"
require "json"
offers = [Mime[:html], Mime[:json], Mime[:xml]]
puts JSON.generate(JSON.parse(STDIN.read).map do |header|
  [true, false].map do |strict|
    ActionDispatch::Http::MimeNegotiation.strict_accept_header = strict
    request = ActionDispatch::Request.new(Rack::MockRequest.env_for("/", "HTTP_ACCEPT" => header))
    raise unless request.should_apply_vary_header?
    request.negotiate_mime(offers).to_s
  end
end)
routed = ActionDispatch::Request.new(Rack::MockRequest.env_for("/up.json", "HTTP_ACCEPT" => "text/html"))
routed.path_parameters = { format: "json" }
raise unless routed.negotiate_mime(offers) == Mime[:json] && !routed.should_apply_vary_header?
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
