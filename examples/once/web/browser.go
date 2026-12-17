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

// InstallHelp selects browser instructions only. Installation itself depends
// on the browser offering a prompt, even on devices with the same user agent.
func (c *ApplicationController) InstallHelp() string {
	agent := c.Request.UserAgent()
	has := func(s string) bool { return strings.Contains(agent, s) }
	switch {
	case has("Edge/"), has("Edg/"), has("EdgA/"), has("EdgiOS/"):
		return "edge"
	case has("Firefox/") && has("Android"):
		return "firefox-android"
	case has("Firefox/"), has("FxiOS/"), has("Chrome/"), has("CriOS/"):
		return ""
	case has("Safari/") && has("iPhone"):
		return "iPhone"
	case has("Safari/") && has("iPad"):
		return "iPad"
	case has("Safari/") && has("Macintosh"):
		return "mac"
	default:
		return "other"
	}
}
