package web

import (
	"context"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/web"
)

type Account struct{ ApplicationController }
type invitation struct {
	Path  string
	Admin bool
}

func (c *Account) Edit(ctx context.Context) (invitation, error) {
	invite, err := domain.Invitations.Find(ctx, c.DB, 1)
	if err != nil {
		return invitation{}, err
	}
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	return invitation{"/join/" + invite.Code, user.Role == "administrator"}, err
}

func (c *Account) Reset(ctx context.Context) (web.Response, error) {
	ok, err := domain.RotateInvite(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return status(403), nil
	}
	return found(c.Request, "/account/edit"), nil
}
