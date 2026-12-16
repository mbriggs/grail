package web

import (
	"context"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type Account struct{ ApplicationController }

func (c Account) actions() web.Actions {
	c.Heading, c.Paths = "Invite people", "/"
	edit := web.Page("account/edit", (*Account).Edit)
	c.Views = loadViews(edit)
	return web.BindActions(c, web.Methods[*Account]{Edit: edit.Run, Create: (*Account).Reset, Update: (*Account).Update}, htmlOnly)
}

type invitation struct {
	Path                string
	Admin, Verification bool
}

func (c *Account) Edit(ctx context.Context) (invitation, error) {
	invite, err := domain.Invitations.Find(ctx, c.DB, 1)
	if err != nil {
		return invitation{}, err
	}
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return invitation{}, err
	}
	account, err := domain.Accounts.Find(ctx, c.DB, 1)
	return invitation{"/join/" + invite.Code, user.Role == "administrator", account.VerifyEmailAddresses}, err
}

func (c *Account) Reset(ctx context.Context) (web.Response, error) {
	ok, err := domain.RotateInvite(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return status(403), nil
	}
	return c.found("/account/edit"), nil
}

func (c *Account) Update(ctx context.Context) (web.Response, error) {
	if !c.Invites.Enabled() {
		return status(404), nil
	}
	enabled, err := params.Checkbox(c.Request.PostForm["account[verify_email_addresses]"])
	if err != nil || c.Request.MultipartForm != nil && len(c.Request.MultipartForm.File) > 0 {
		return status(400), nil
	}
	ok, err := domain.RequireVerification(ctx, c.DB, c.UserID, enabled)
	if err != nil {
		return nil, err
	}
	if !ok {
		return status(403), nil
	}
	return c.found("/account/edit"), nil
}
