package authentication

import (
	"context"
	"io/fs"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

type UsersController struct{ InvitedController }

func (c UsersController) actions(files fs.FS) web.Actions {
	c.Heading = "Sign up"
	show := web.Page("authentication/registration/show", (*UsersController).Alert)
	c.Views = web.MustLoadApplicationViews(files, show)
	return web.BindActions(c, web.Methods[*UsersController]{Show: show.Run, Create: (*UsersController).Create}, web.SensitiveHTML)
}

func (*UsersController) Filters() web.Filters[*UsersController] {
	return web.Filters[*UsersController]{
		{Before: (*UsersController).verifyEmail},
	}
}

func (c *UsersController) Create(ctx context.Context) (web.Response, error) {
	return c.register(func(input accounts.Registration) (string, error) {
		return c.MailLinks.Join(ctx, c.DB, c.code, c.token, input)
	})
}

func (c *UsersController) verifyEmail(context.Context) (web.Response, error) {
	if !c.verificationRequired() {
		return nil, nil
	}
	target := c.FormPath() + "/" + paths.EmailVerification
	tokens := c.Query[paths.VerificationToken]
	if len(tokens) == 0 || (len(tokens) == 1 && tokens[0] == "") {
		return web.RedirectTo(target, 302), nil
	}
	if len(tokens) == 1 {
		c.VerifiedEmail = c.MailLinks.Address(c.code, tokens[0])
		if c.VerifiedEmail != "" {
			c.token = tokens[0]
			return nil, nil
		}
	}
	return c.RedirectAlert(target, "That link has expired. Ask for a new one.")
}
