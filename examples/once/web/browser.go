package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/web"
)

var supported = web.BrowserVersions{Safari: "17.2", Chrome: "120", Firefox: "121", Opera: "104", BlockIE: true}

type browserChoice struct{ Name, Icon, Minimum string }

const upgradePage web.View[*Access, []browserChoice] = "session/upgrade.html.grail"

func (c *ApplicationController) checkBrowser(context.Context) (web.Response, error) {
	if supported.Allows(c.Request.UserAgent()) {
		return nil, nil
	}
	c.Heading = "Unsupported browser"
	c.Header().Set("Cache-Control", "no-store")
	c.Header().Set("Content-Type", "text/html; charset=utf-8")
	return func(w http.ResponseWriter) error {
		page := Access{ApplicationController: *c}
		return upgradePage.Execute(w, c.upgrade.Snapshot(), &page, []browserChoice{
			{"Safari", "safari.svg", supported.Safari},
			{"Chrome", "chrome.svg", supported.Chrome},
			{"Firefox", "firefox.svg", supported.Firefox},
			{"Opera", "opera.svg", supported.Opera},
		})
	}, nil
}

// Platform selects help text and device labels. The browser decides whether to offer
// installation and notification permissions.
type platform struct{ Browser, System, Version string }

func (c *ApplicationController) Platform() platform {
	return platformFor(c.Request.UserAgent())
}

func platformFor(agent string) platform {
	has := func(s string) bool { return strings.Contains(agent, s) }
	p := platform{Browser: "browser", System: "system"}
	switch {
	case has("iPhone"):
		p.System = "iPhone"
	case has("iPad"):
		p.System = "iPad"
	case has("Android"):
		p.System = "Android"
	case has("Macintosh"):
		p.System = "macOS"
	case has("Windows"):
		p.System = "Windows"
	}
	// Derivatives also advertise the engine they use. Prefer their own name.
	for _, product := range []struct{ token, name string }{
		{"Edge", "Edge"}, {"Edg", "Edge"}, {"EdgA", "Edge"}, {"EdgiOS", "Edge"},
		{"Firefox", "Firefox"}, {"FxiOS", "Firefox"}, {"Chrome", "Chrome"}, {"CriOS", "Chrome"},
	} {
		if _, suffix, ok := strings.Cut(agent, product.token+"/"); ok {
			p.Browser, p.Version = product.name, productVersion(suffix)
			return p
		}
	}
	if has("Safari/") {
		p.Browser = "Safari"
		_, suffix, _ := strings.Cut(agent, "Version/")
		p.Version = productVersion(suffix)
	}
	return p
}

func productVersion(s string) string {
	v, _, _ := strings.Cut(s, " ")
	if len(v) > 32 || strings.Trim(v, "0123456789.") != "" {
		return ""
	}
	return v
}

// DeviceName identifies a saved subscription independently of the browser
// displaying the list. Never echo arbitrary user-agent comments.
func (*PushSubscriptions) DeviceName(agent string) string {
	p := platformFor(agent)
	label := p.Browser
	if label == "browser" {
		label = "Unknown browser"
	}
	if p.Version != "" {
		label += " " + p.Version
	}
	if p.System != "system" {
		label += " on " + p.System
	}
	return label
}

func (p platform) AppleMobile() bool { return p.System == "iPhone" || p.System == "iPad" }

func (p platform) InstallHelp() string {
	switch {
	case p.Browser == "Edge":
		return "edge"
	case p.Browser == "Firefox" && p.System == "Android":
		return "firefox-android"
	case p.Browser == "Firefox", p.Browser == "Chrome":
		return ""
	case p.Browser == "Safari" && p.AppleMobile():
		return p.System
	case p.Browser == "Safari" && p.System == "macOS":
		return "mac"
	default:
		return "other"
	}
}
