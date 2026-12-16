package web

import (
	"context"
	"strings"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type Account struct{ ApplicationController }

func (c Account) actions() web.Actions {
	c.Heading, c.Paths = "Account settings", "/"
	edit := web.Page("account/edit", (*Account).Edit)
	c.Views = loadViews(edit)
	return web.BindActions(c, web.Methods[*Account]{Edit: edit.Run, Create: (*Account).Reset, Update: (*Account).Update}, web.HTMLOnly)
}

type accountPage struct {
	domain.AccountDetails
	People domain.PeoplePage
	Alert  string
}

func (c *Account) Edit(ctx context.Context) (accountPage, error) {
	details, err := domain.SettingsFor(ctx, c.DB, c.UserID)
	if err != nil {
		return accountPage{}, err
	}
	alert, err := c.alert(ctx)
	if err != nil {
		return accountPage{}, err
	}
	people, err := domain.People(ctx, c.DB, c.UserID, 1)
	return accountPage{AccountDetails: details, Alert: alert, People: people}, err
}

func (c *Account) Reset(ctx context.Context) (web.Response, error) {
	return c.moderated("/account/edit", domain.RotateInvite(ctx, c.DB, c.UserID))
}

var accountFields = params.Permit(
	model.Field[domain.Settings, bool]("restrict_custom_emoji_to_administrators"),
	model.Field[domain.Settings, string]("name"),
	model.Field[domain.Settings, bool]("verify_email_addresses"),
	model.Field[domain.Settings, bool]("restrict_room_creation"),
).WithRoot("account").Must()

func (c *Account) Update(ctx context.Context) (web.Response, error) {
	r := c.Request
	if form := r.MultipartForm; form != nil && len(form.File) > 0 {
		if len(form.File) != 1 || len(form.File["account[logo]"]) == 0 {
			return status(400), nil
		}
		for key := range r.PostForm {
			if strings.HasPrefix(key, "account[") {
				return status(400), nil
			}
		}
		file, ok := web.SingleFile(r, "account[logo]", 1<<20)
		if !ok {
			return c.redirectAlert("/account/edit", domain.ErrLogo.Error())
		}
		return c.upload(ctx, file)
	}
	edit, err := web.Permitted(c.Request, accountFields)
	if err != nil {
		return status(400), nil
	}
	if edit.VerifyEmailAddresses != nil && !c.Invites.Enabled() {
		return status(404), nil
	}
	err = domain.UpdateSettings(ctx, c.DB, c.UserID, edit)
	if err == domain.ErrAccountName {
		return c.redirectAlert("/account/edit", err.Error())
	}
	return c.moderated("/account/edit", err)
}
