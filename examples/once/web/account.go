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
	return web.BindActions(c, web.Methods[*Account]{Edit: edit.Run, Create: (*Account).Reset, Update: (*Account).Update}, web.HTMLOnly)
}

type invitation struct {
	People                          domain.PeoplePage
	Path                            string
	Admin, Verification, Restricted bool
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
	if err != nil {
		return invitation{}, err
	}
	people, err := domain.People(ctx, c.DB, c.UserID, 1)
	return invitation{People: people, Path: "/join/" + invite.Code, Admin: user.Role == "administrator", Verification: account.VerifyEmailAddresses, Restricted: account.RestrictRoomCreation}, err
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
	r := c.Request
	if r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		return status(400), nil
	}
	read := func(key string) (*bool, error) {
		if !r.PostForm.Has(key) {
			return nil, nil
		}
		value, err := params.Checkbox(r.PostForm[key])
		return &value, err
	}
	verify, err := read("account[verify_email_addresses]")
	if err != nil {
		return status(400), nil
	}
	if verify != nil && !c.Invites.Enabled() {
		return status(404), nil
	}
	restricted, err := read("account[restrict_room_creation]")
	if err != nil || restricted == nil && verify == nil {
		return status(400), nil
	}
	ok, err := domain.UpdateSettings(ctx, c.DB, c.UserID, verify, restricted)
	if err != nil {
		return nil, err
	}
	if !ok {
		return status(403), nil
	}
	return c.found("/account/edit"), nil
}
