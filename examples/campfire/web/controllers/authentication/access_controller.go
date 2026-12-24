package authentication

import (
	"cmp"
	"context"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type AccessController struct {
	MailLinks    accounts.MailLinks
	SupportEmail string
	Brand        accounts.LoginPage
	controllers.ApplicationController
	Joining bool
}

func (c *AccessController) loginPage(ctx context.Context) (web.Response, error) {
	if err := c.loadBrand(ctx); err != nil {
		return nil, err
	}
	if !c.Brand.HasUsers {
		return c.Redirect("/first_run"), nil
	}
	return nil, nil
}

func (c *AccessController) loadBrand(ctx context.Context) error {
	page, err := accounts.SignInPage(ctx, c.DB)
	if err != nil {
		return err
	}
	c.Brand, c.Branding = page, page.Branding
	return nil
}

const tooManyRequests = "Too many requests. Try again in a few minutes."

type linkForm struct {
	Action, Message string
	controllers.Feedback
}

func (f linkForm) Prompt() string { return cmp.Or(f.Alert, f.Notice, f.Message) }

func (c *AccessController) linkForm(action, prompt string) (linkForm, error) {
	return linkForm{action, prompt, c.Feedback()}, nil
}

func (c *AccessController) allowMail(ctx context.Context, scope, address string) (bool, error) {
	limit := web.RateLimit{Scope: scope + "/address", Max: 3, Within: 15 * time.Minute}
	return limit.Allow(ctx, c.Limits, address)
}

func (AccessController) PasswordHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Enter your password",
		Spanish:    "Introduce tu contraseña",
		French:     "Saisissez votre mot de passe",
		Hindi:      "अपना पासवर्ड दर्ज करें",
		German:     "Geben Sie Ihr Passwort ein",
		Portuguese: "Insira sua senha",
		Japanese:   "パスワードを入力してください",
	}
}

// EmailAutocomplete asks for a new address from a guest and a saved login otherwise.
func (c *AccessController) EmailAutocomplete() string {
	if c.Joining {
		return "email"
	}
	return "username"
}
