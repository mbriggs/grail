package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type PushSubscriptions struct {
	ApplicationController
	lookup accounts.LookupIP
}

const pushPath = "/users/me/push_subscriptions"

var pushFields = params.Permit(accounts.PushSubscriptions.Endpoint, accounts.PushSubscriptions.P256dhKey, accounts.PushSubscriptions.AuthKey).Must()

func (c PushSubscriptions) actions() web.Actions {
	c.Paths, c.Heading = pushPath, "Push Notification Subscriptions"
	index := web.Page("push_subscriptions/index", (*PushSubscriptions).Index).WithLayout("layouts/panel")
	c.Views = loadViews(index)
	return web.BindActions(c, web.Methods[*PushSubscriptions]{Index: index.Run, Create: (*PushSubscriptions).Create, Destroy: (*PushSubscriptions).Destroy})
}

type devicePage struct {
	Back    string
	Devices []accounts.PushSubscription
}

func (c *PushSubscriptions) Index(ctx context.Context) (devicePage, error) {
	back, err := c.backToRoom(ctx)
	if err != nil {
		return devicePage{}, err
	}
	devices, err := accounts.Devices(c.UserID).Order(accounts.PushSubscriptions.ID.Asc()).All(ctx, c.DB)
	return devicePage{Back: back, Devices: devices}, err
}

func (c *PushSubscriptions) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	object, err := web.JSONOrForm(r, pushFields.Root())
	if err != nil {
		return nil, err
	}
	var sub accounts.PushSubscription
	if object != nil {
		sub, err = pushFields.ApplyJSON(sub, object)
	} else {
		sub, err = web.Permitted(r, pushFields)
	}
	if err != nil {
		return web.Head(400), nil
	}
	sub.UserAgent = r.UserAgent()
	err = sub.Register(ctx, c.DB, sessionCookie.Token(r), c.lookup)
	if report.Single(err) && errors.Is(err, accounts.ErrUnauthorized) {
		return web.Head(401), nil
	}
	if report.Single(err) && errors.Is(err, accounts.ErrPushEndpoint) {
		return web.Head(422), nil
	}
	return web.Head(http.StatusOK), err
}

func (c *PushSubscriptions) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	_, err = accounts.Devices(c.UserID).Where(accounts.PushSubscriptions.ID.Eq(id)).DeleteAll(ctx, c.DB)
	return c.Redirect(pushPath), err
}

func (c *PushSubscriptions) TestPath(id int64) string {
	return c.Paths.Show(id) + "/test_notifications"
}

type TestNotifications struct{ ApplicationController }

func (c TestNotifications) actions() web.Actions {
	return web.BindActions(c, web.Methods[*TestNotifications]{Create: (*TestNotifications).Create})
}

func (c *TestNotifications) Create(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	return c.Redirect(pushPath), chat.TestNotification(ctx, c.DB, c.UserID, id)
}
