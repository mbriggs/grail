package authentication

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type InvitedController struct{ RegistrationController }

func (*InvitedController) Filters() web.Filters[*InvitedController] {
	return web.Filters[*InvitedController]{
		{Skip: "session"},
		{Before: (*InvitedController).requireGuest},
		{Before: (*InvitedController).verifyJoinCode},
	}
}

func (c *InvitedController) requireGuest(ctx context.Context) (web.Response, error) {
	_, err := accounts.CurrentViewer(ctx, c.DB, controllers.SessionCookie.Token(c.Request))
	if err == nil {
		return web.RedirectTo("/", 302), nil
	}
	if report.IsOnly(err, accounts.ErrUnauthorized) {
		return nil, nil
	}
	return nil, err
}

func (c *InvitedController) verifyJoinCode(ctx context.Context) (web.Response, error) {
	c.Joining = true
	c.code = c.Request.PathValue(inviteParam)
	page, err := accounts.JoinPage(ctx, c.DB, c.code)
	c.Brand, c.Branding = page, page.Branding
	return nil, err
}

func (c *InvitedController) verificationRequired() bool {
	return c.MailLinks.Enabled() && c.Brand.VerifyEmailAddresses
}
