package web

import (
	"context"
	"net/http"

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
