package web

import (
	"context"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type Account struct{ PageController }

func (*Account) Filters() web.Filters[*Account] {
	return web.Filters[*Account]{{Before: (*Account).requireAdmin, Except: []string{"Edit"}}}
}

func (c Account) actions() web.Actions {
	c.Heading = "Account settings"
	edit := web.Page("account/edit", (*Account).Edit)
	c.Views = loadViews(edit)
	return web.BindActions(c, web.Methods[*Account]{Edit: edit.Run, Create: (*Account).Reset, Update: (*Account).Update}, web.HTMLOnly)
}

type accountPage struct {
	accounts.AccountDetails
	Back   string
	People accounts.PeoplePage
	controllers.Feedback
}

func (c *Account) LogoControl() helpers.PhotoControl {
	control := helpers.PhotoControl{Action: c.AccountPath(), Field: "account[logo]", Label: "Account logo", Source: c.SmallLogoPath(), Alt: "Account logo", Logo: true}
	if c.LogoVersion != "" {
		control.Delete = paths.LogoPath
		control.Remove = "Delete logo"
	}
	return control
}

func (c *Account) Edit(ctx context.Context) (accountPage, error) {
	page, err := pageNumber(c.Query)
	if err != nil {
		return accountPage{}, err
	}
	details, err := c.Viewer.AccountSettings(ctx, c.DB)
	if err != nil {
		return accountPage{}, err
	}
	back, err := c.backToRoom(ctx)
	if err != nil {
		return accountPage{}, err
	}
	people, err := c.Viewer.People(ctx, c.DB, page, true)
	return accountPage{Back: back, AccountDetails: details, Feedback: c.Feedback(), People: people}, err
}

func (c *Account) Reset(ctx context.Context) (web.Response, error) {
	return c.moderated(editAccountPath, accounts.RotateInvite(ctx, c.DB, c.UserID))
}

type setting = model.Field[accounts.Settings, bool]

const (
	roomCreation setting = "restrict_room_creation"
	voiceNotes   setting = "voice_notes_enabled"
	customEmoji  setting = "restrict_custom_emoji_to_administrators"
	verifyEmail  setting = "verify_email_addresses"
)

var accountFields = params.Permit(
	model.Field[accounts.Settings, string]("name"), roomCreation, voiceNotes, customEmoji, verifyEmail,
).WithRoot("account").WithCheckboxes().Must()

type accountSwitch struct {
	Field       setting
	Label, Icon string
	Checked     bool
}

func (c *Account) Switches(a accounts.AccountDetails) []accountSwitch {
	switches := []accountSwitch{
		{roomCreation, "Must be admin to create new rooms", "crown", a.RestrictRoomCreation},
		{voiceNotes, "Voice notes", "microphone", a.VoiceNotesEnabled},
		{customEmoji, "Must be admin to add custom emoji", "boost", a.RestrictEmoji},
	}
	if c.MailLinks.Enabled() {
		switches = append(switches, accountSwitch{verifyEmail, "Verify email addresses on signup", "email", a.VerifyEmailAddresses})
	}
	return switches
}

func (c *Account) Update(ctx context.Context) (web.Response, error) {
	r := c.Request
	if form := r.MultipartForm; form != nil && len(form.File) > 0 {
		if len(form.File) != 1 || len(form.File["account[logo]"]) == 0 {
			return web.Head(400), nil
		}
		for key := range r.PostForm {
			if strings.HasPrefix(key, "account[") {
				return web.Head(400), nil
			}
		}
		file, ok := web.SingleFile(r, "account[logo]", accounts.LogoLimit)
		if !ok {
			return c.RedirectAlert(editAccountPath, accounts.ErrLogo.Error())
		}
		return c.upload(ctx, file)
	}
	edit, err := web.Permitted(c.Request, accountFields)
	if err != nil {
		return web.Head(400), nil
	}
	if edit.VerifyEmailAddresses != nil && !c.MailLinks.Enabled() {
		return web.Head(404), nil
	}
	err = accounts.UpdateSettings(ctx, c.DB, c.UserID, edit)
	if err == accounts.ErrAccountName {
		return c.RedirectAlert(editAccountPath, err.Error())
	}
	return c.saved(err)
}

func (c *Account) saved(err error) (web.Response, error) {
	if err != nil {
		return c.moderated(editAccountPath, err)
	}
	return c.RedirectNotice(editAccountPath, "✓")
}
