package account

import (
	"context"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type AccountsController struct {
	BaseController
	mailEnabled bool
}

func (*AccountsController) Filters() web.Filters[*AccountsController] {
	return web.Filters[*AccountsController]{{Before: (*AccountsController).requireAdmin, Only: []string{"Update"}}}
}

const (
	accountEdit     web.View[*AccountsController, accountPage] = "account/edit.html.grail"
	accountSettings web.View[*AccountsController, accountPage] = "account/_settings.html.grail"
)

func (c AccountsController) actions() web.Actions {
	c.Heading = "Account settings"
	c.LoadViews(accountEdit, accountSettings.WithoutLayout())
	return web.BindActions(c, web.Methods[*AccountsController]{Edit: (*AccountsController).Edit, Update: (*AccountsController).Update}, web.HTMLOnly)
}

type accountPage struct {
	controllers.Feedback
	Back string
	accounts.AccountDetails
	People accounts.PeoplePage
}

func (c *AccountsController) LogoControl() helpers.PhotoControl {
	control := helpers.PhotoControl{Action: c.AccountPath(), Field: "account[logo]", Label: "Account logo", Source: c.SmallLogoPath(), Alt: "Account logo", Logo: true}
	if c.LogoVersion != "" {
		control.Delete = paths.LogoPath
		control.Remove = "Delete logo"
	}
	return control
}

func (c *AccountsController) Edit(ctx context.Context) (web.Response, error) {
	page, err := controllers.PageNumber(c.Query)
	if err != nil {
		return nil, err
	}
	details, err := c.Viewer.AccountSettings(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	data := accountPage{AccountDetails: details, Feedback: c.Feedback()}
	if c.WantsFrame("settings") && details.Admin {
		return web.Render(c, accountSettings, data, 200), nil
	}
	return c.page(ctx, data, page, 200)
}

func (c *AccountsController) page(ctx context.Context, data accountPage, page int32, status int) (web.Response, error) {
	var err error
	data.Back, err = c.BackToRoom(ctx)
	if err != nil {
		return nil, err
	}
	data.People, err = c.Viewer.People(ctx, c.DB, page, true)
	return web.Render(c, accountEdit, data, status), err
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

func (c *AccountsController) Switches(a accounts.AccountDetails) []accountSwitch {
	switches := []accountSwitch{
		{roomCreation, "Must be admin to create new rooms", "crown", a.RestrictRoomCreation},
		{voiceNotes, "Voice notes", "microphone", a.VoiceNotesEnabled},
		{customEmoji, "Must be admin to add custom emoji", "boost", a.RestrictEmoji},
	}
	if c.mailEnabled {
		switches = append(switches, accountSwitch{verifyEmail, "Verify email addresses on signup", "email", a.VerifyEmailAddresses})
	}
	return switches
}

func (c *AccountsController) Update(ctx context.Context) (web.Response, error) {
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
			return c.RedirectAlert(paths.EditAccount, accounts.ErrLogo.Error())
		}
		return c.upload(ctx, file)
	}
	edit, err := web.Permitted(c.Request, accountFields)
	if err != nil {
		return web.InvalidInput(err)
	}
	if edit.VerifyEmailAddresses != nil && !c.mailEnabled {
		return web.Head(404), nil
	}
	err = accounts.UpdateSettings(ctx, c.DB, c.UserID, edit)
	if message, ok := web.ValidationMessage(err, accounts.ErrAccountName); ok {
		details, detailsErr := c.Viewer.AccountSettings(ctx, c.DB)
		if detailsErr != nil {
			return nil, detailsErr
		}
		if edit.Name != nil {
			details.Name = *edit.Name
		}
		return c.page(ctx, accountPage{AccountDetails: details, Feedback: controllers.Feedback{Alert: message}}, 1, http.StatusUnprocessableEntity)
	}
	return c.saved(err)
}

func (c *AccountsController) saved(err error) (web.Response, error) {
	if err != nil {
		return c.moderated(paths.EditAccount, err)
	}
	return c.RedirectNotice(paths.EditAccount, "✓")
}

func (c *AccountsController) upload(ctx context.Context, file *multipart.FileHeader) (web.Response, error) {
	data, err := web.ReadUpload(file)
	if err != nil {
		return nil, err
	}
	err = accounts.SetLogo(ctx, c.DB, c.UserID, data)
	if message, ok := web.ValidationMessage(err, accounts.ErrLogo); ok {
		return c.RedirectAlert(paths.EditAccount, message)
	}
	return c.saved(err)
}

func (c *AccountsController) Invitation(code string, admin bool) helpers.SharedLink {
	return helpers.SharedLink{
		ID: "invite_url", Regenerate: admin, URL: c.AbsoluteURL(paths.Join(code)), Label: "join link",
		Title: "Link to join Campfire", Text: "Hit this link to join me in Campfire and start chatting.",
	}
}

func (*AccountsController) AccountNameHelp() helpers.Translations {
	return helpers.Translations{
		English: "Name this account", Spanish: "Nombre de esta cuenta", French: "Nommez ce compte",
		Hindi: "इस खाते का नाम दें", German: "Benennen Sie dieses Konto", Portuguese: "Dê um nome a essa conta", Japanese: "アカウントに名前を付ける",
	}
}
