package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/web"
)

var supported = web.BrowserVersions{Safari: "17.2", Chrome: "120", Firefox: "121", Opera: "104", BlockIE: true}

type browserChoice struct{ Name, Icon, Minimum string }

const upgradePage web.View[*ApplicationController, []browserChoice] = "session/upgrade.html.grail"

func (c *ApplicationController) checkBrowser(context.Context) (web.Response, error) {
	agent := c.Request.UserAgent()
	if supported.Allows(agent) {
		return nil, nil
	}
	c.Heading = "Unsupported browser"
	// Apple Messages sends both names when fetching a link preview.
	agent = strings.ToLower(agent)
	if strings.Contains(agent, "facebookexternalhit") && strings.Contains(agent, "twitterbot") {
		c.Heading = "Campfire"
	}
	c.Header().Set("Cache-Control", "no-store")
	c.Header().Set("Content-Type", "text/html; charset=utf-8")
	return func(w http.ResponseWriter) error {
		return upgradePage.Execute(w, c.upgrade.Snapshot(), c, []browserChoice{
			{"Safari", "safari.svg", supported.Safari},
			{"Chrome", "chrome.svg", supported.Chrome},
			{"Firefox", "firefox.svg", supported.Firefox},
			{"Opera", "opera.svg", supported.Opera},
		})
	}, nil
}

// Platform selects help text and device labels. The browser decides whether to offer
// installation and notification permissions.
type platform web.BrowserInfo

func (c *ApplicationController) Platform() platform {
	p := web.ParseBrowser(c.Request.UserAgent())
	if p.Browser == "" {
		p.Browser = "browser"
	}
	if p.System == "" {
		p.System = "system"
	}
	return platform(p)
}

// DeviceName identifies a saved subscription independently of the browser
// displaying the list. Never echo arbitrary user-agent comments.
func (*PushSubscriptions) DeviceName(agent string) string {
	p := web.ParseBrowser(agent)
	label := p.Browser
	if label == "" {
		label = "Unknown browser"
	}
	if p.Version != "" {
		label += " " + p.Version
	}
	if p.System != "" {
		label += " on " + p.System
	}
	return label
}

func (p platform) AppleMobile() bool { return p.System == "iPhone" || p.System == "iPad" }

func (p platform) ShowInstallHelp() bool {
	switch p.Browser {
	case "Chrome":
		return p.AppleMobile()
	case "Firefox":
		return p.System == "Android" || p.AppleMobile()
	default:
		return true
	}
}
