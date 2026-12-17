package web

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type PushSubscriptions struct{ ApplicationController }

const pushPath = "/users/me/push_subscriptions"

var pushFields = params.Permit(domain.PushSubscriptions.Endpoint, domain.PushSubscriptions.P256dhKey, domain.PushSubscriptions.AuthKey).Must()

func (c PushSubscriptions) actions() web.Actions {
	c.Paths, c.Heading = pushPath, "Push Notification Subscriptions"
	index := web.Page("push_subscriptions/index", (*PushSubscriptions).Index)
	c.Views = loadViews(index)
	return web.BindActions(c, web.Methods[*PushSubscriptions]{Index: index.Run, Create: (*PushSubscriptions).Create, Destroy: (*PushSubscriptions).Destroy})
}

func (c *PushSubscriptions) Index(ctx context.Context) ([]domain.PushSubscription, error) {
	return domain.PushSubscriptions.Where(domain.PushSubscriptions.UserID.Eq(c.UserID)).Order(domain.PushSubscriptions.ID.Asc()).All(ctx, c.DB)
}

func (c *PushSubscriptions) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	var sub domain.PushSubscription
	var err error
	switch media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media {
	case web.JSON:
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			return nil, readErr
		}
		obj, ok := params.JSONObject(body)
		if !ok {
			return web.Head(400), nil
		}
		fields, ok := params.JSONObject(obj[pushFields.Root()])
		if !ok {
			return web.Head(400), nil
		}
		sub, err = pushFields.ApplyJSON(sub, fields)
	case "application/x-www-form-urlencoded", "multipart/form-data":
		sub, err = web.Permitted(r, pushFields)
	default:
		return web.Head(415), nil
	}
	if err != nil {
		return web.Head(400), nil
	}
	sub.UserAgent = r.UserAgent()
	err = sub.Register(ctx, c.DB, sessionCookie.Token(r))
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return web.Head(401), nil
	}
	if report.Single(err) && errors.Is(err, domain.ErrPushEndpoint) {
		return web.Head(422), nil
	}
	return web.Head(http.StatusOK), err
}

func (c *PushSubscriptions) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	_, err = domain.PushSubscriptions.Where(domain.PushSubscriptions.UserID.Eq(c.UserID), domain.PushSubscriptions.ID.Eq(id)).DeleteAll(ctx, c.DB)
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
	return c.Redirect(pushPath), domain.TestNotification(ctx, c.DB, c.UserID, id)
}
