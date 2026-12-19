package web

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

// Compare Campfire's explicit version policy and Rails' modern preset.
// The same Opera client changes eligibility between those two policies.
func TestRailsBrowserVersions(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const mac = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) "
	const phone = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) AppleWebKit/605.1.15 "
	const chrome = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/119.0.0.0 Safari/537.36"
	const firefox = "Mozilla/5.0 (X11; Linux x86_64) Gecko/20100101 Firefox/"
	campfire := BrowserVersions{Safari: "17.2", Chrome: "120", Firefox: "121", Opera: "104", BlockIE: true}
	modern := campfire
	modern.Opera = "106"
	var input bytes.Buffer
	for _, agent := range []string{
		"", "curl/8.0", "Mozilla/5.0 (Windows NT 10.0; WOW64; Trident/7.0; rv:11.0) like Gecko",
		mac + "Version/17.1 Safari/605.1.15", mac + "Version/17.2.0 Safari/605.1.15", mac + "Version/17.10 Safari/605.1.15",
		phone + "Mobile/15E148 Safari/604.1", phone + "CriOS/120.0 Mobile/15E148 Safari/604.1",
		phone + "Version/16.0 Mobile/15E148 Safari/604.1 facebookexternalhit/1.1 Twitterbot/1.0",
		chrome, chrome + " (compatible; Googlebot/2.1)", chrome + " Chrome-Lighthouse", chrome + " Edg/119", chrome + " Vivaldi/6",
		phone + "FxiOS/130.0 Mobile/15E148 Safari/605.1.15",
		phone + "EdgiOS/130.0 Mobile/15E148 Safari/605.1.15",
		phone + "Mobile/15E148", phone + "Mobile/15E148 MicroMessenger/8.0",
		"Mozilla/5.0 (iPad; CPU OS 17_1 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148",
		"Mozilla/5.0 (iPad; CPU OS 17_2 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148",
		"Mozilla/5.0 (Android 13; Mobile; rv:119.0) Gecko/119.0 Firefox/119.0",
		"Mozilla/5.0 (Linux; Android 10; K; wv) AppleWebKit/537.36 Version/4.0 Chrome/119.0 Mobile Safari/537.36",
		chrome + " OPR/103.0", chrome + " OPR/104.0", chrome + " OPR/106.0", firefox + "114.0", firefox + "121.0",
	} {
		if err := json.NewEncoder(&input).Encode([]any{agent, campfire.Allows(agent), modern.Allows(agent)}); err != nil {
			t.Fatal(err)
		}
	}
	const ruby = `
require "action_controller"
require "json"
class Gate < ActionController::Base
  allow_browser versions: { safari: 17.2, chrome: 120, firefox: 121, opera: 104, ie: false },
    only: :campfire, block: -> { head :upgrade_required }
  allow_browser versions: :modern, only: :modern, block: -> { head :upgrade_required }
  def campfire = head :ok
  def modern = head :ok
end
STDIN.each_line do |line|
  agent, campfire, modern = JSON.parse(line)
  {campfire: campfire, modern: modern}.each do |policy, allowed|
    env = Rack::MockRequest.env_for("/", "HTTP_USER_AGENT" => agent)
    status, _, body = Gate.action(policy).call(env)
    body.close if body.respond_to?(:close)
    abort "#{policy} #{agent.inspect} Rails #{status} Grail allowed #{allowed}" unless status == (allowed ? 200 : 426)
  end
end
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionpack/lib", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-e", ruby)
	cmd.Stdin = &input
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}
