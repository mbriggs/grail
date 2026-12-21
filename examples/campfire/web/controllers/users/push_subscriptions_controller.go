package users

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/browser"
)

type PushSubscriptionsController struct {
	lookup accounts.LookupIP
	controllers.ApplicationController
}

var pushFields = params.Permit(accounts.PushSubscriptions.Endpoint, accounts.PushSubscriptions.P256dhKey, accounts.PushSubscriptions.AuthKey).Must()

func (c PushSubscriptionsController) actions() web.Actions {
	c.Paths, c.Heading = web.Paths(c.PushPath()), "Push Notification Subscriptions"
	index := web.Page("users/push_subscriptions/index", (*PushSubscriptionsController).Index)
	c.LoadViews(index)
	return web.BindActions(c, web.Methods[*PushSubscriptionsController]{
		Index:   index.Run,
		Create:  (*PushSubscriptionsController).Create,
		Destroy: web.WithID((*PushSubscriptionsController).Destroy),
	})
}

type devicePage struct {
	Back    string
	Devices []accounts.PushSubscription
}

func (c *PushSubscriptionsController) Index(ctx context.Context) (devicePage, error) {
	back, err := c.BackToRoom(ctx)
	if err != nil {
		return devicePage{}, err
	}
	devices, err := accounts.Devices(c.UserID).Order(accounts.PushSubscriptions.ID.Asc()).All(ctx, c.Records())
	return devicePage{Back: back, Devices: devices}, err
}

func (c *PushSubscriptionsController) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	input, err := web.JSONOrForm(r, pushFields.Root())
	if err != nil {
		return nil, err
	}
	sub, err := web.Permitted(input, pushFields)
	if err != nil {
		return web.InvalidInput(err)
	}
	sub.UserAgent = r.UserAgent()
	err = sub.Register(ctx, c.DB, controllers.SessionCookie.Token(r), c.lookup)
	if errors.Is(err, accounts.ErrUnauthorized) {
		return web.Head(401), nil
	}
	if errors.Is(err, accounts.ErrPushEndpoint) {
		return web.Head(422), nil
	}
	return web.Head(http.StatusOK), err
}

func (c *PushSubscriptionsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	_, err := accounts.Device(c.UserID, id).DeleteAll(ctx, c.Records())
	return c.Redirect(c.PushPath()), err
}

func (c *PushSubscriptionsController) TestPath(id int64) string {
	return c.Paths.Show(id) + "/" + testNotifications
}

// DeviceName identifies a saved subscription independently of the browser
// displaying the list. Never echo arbitrary user-agent comments.
func (*PushSubscriptionsController) DeviceName(agent string) string {
	p := browser.Parse(agent)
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
