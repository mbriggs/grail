package web

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type PushSubscriptions struct {
	PageController
	lookup accounts.LookupIP
}

var pushFields = params.Permit(accounts.PushSubscriptions.Endpoint, accounts.PushSubscriptions.P256dhKey, accounts.PushSubscriptions.AuthKey).Must()

func (c PushSubscriptions) actions() web.Actions {
	c.Paths, c.Heading = web.Paths(c.PushPath()), "Push Notification Subscriptions"
	index := web.Page("push_subscriptions/index", (*PushSubscriptions).Index)
	c.Views = loadViews(index)
	return web.BindActions(c, web.Methods[*PushSubscriptions]{Index: index.Run, Create: (*PushSubscriptions).Create, Destroy: web.WithID((*PushSubscriptions).Destroy)})
}

type devicePage struct {
	Back    string
	Devices []accounts.PushSubscription
}

func (c *PushSubscriptions) Index(ctx context.Context) (devicePage, error) {
	back, err := c.BackToRoom(ctx)
	if err != nil {
		return devicePage{}, err
	}
	devices, err := accounts.Devices(c.UserID).Order(accounts.PushSubscriptions.ID.Asc()).All(ctx, c.DB)
	return devicePage{Back: back, Devices: devices}, err
}

func (c *PushSubscriptions) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	input, err := web.JSONOrForm(r, pushFields.Root())
	if err != nil {
		return nil, err
	}
	sub, err := web.Permitted(input, pushFields)
	if err != nil {
		return web.Head(400), nil
	}
	sub.UserAgent = r.UserAgent()
	err = sub.Register(ctx, c.DB, controllers.SessionCookie.Token(r), c.lookup)
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return web.Head(401), nil
	}
	if report.IsOnly(err, accounts.ErrPushEndpoint) {
		return web.Head(422), nil
	}
	return web.Head(http.StatusOK), err
}

func (c *PushSubscriptions) Destroy(ctx context.Context, id int64) (web.Response, error) {
	_, err := accounts.Device(c.UserID, id).DeleteAll(ctx, c.DB)
	return c.Redirect(c.PushPath()), err
}

func (c *PushSubscriptions) TestPath(id int64) string {
	return c.Paths.Show(id) + "/" + testNotifications
}

type TestNotifications struct{ PageController }

func (c TestNotifications) actions() web.Actions {
	return web.BindActions(c, web.Methods[*TestNotifications]{Create: web.WithID((*TestNotifications).Create)})
}

func (c *TestNotifications) Create(ctx context.Context, id int64) (web.Response, error) {
	return c.Redirect(c.PushPath()), chat.TestNotification(ctx, c.DB, c.UserID, id)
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
