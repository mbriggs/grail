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

// Platform selects help text only. The browser decides whether to offer
// installation and notification permissions.
type platform struct{ Browser, System string }

func (c *ApplicationController) Platform() platform {
	agent := c.Request.UserAgent()
	has := func(s string) bool { return strings.Contains(agent, s) }
	p := platform{"browser", "system"}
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
	switch {
	case has("Edge/"), has("Edg/"), has("EdgA/"), has("EdgiOS/"):
		p.Browser = "Edge"
	case has("Firefox/"), has("FxiOS/"):
		p.Browser = "Firefox"
	case has("Chrome/"), has("CriOS/"):
		p.Browser = "Chrome"
	case has("Safari/"):
		p.Browser = "Safari"
	}
	return p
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
