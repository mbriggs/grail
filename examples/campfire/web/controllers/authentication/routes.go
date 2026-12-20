// Package authentication handles Campfire sign-in, account registration and password recovery.
package authentication

import (
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

const (
	inviteParam = "code"
	tokenParam  = "token"
)

func Register(root web.Routes, access AccessController) {
	session := root.Resource(paths.Session, SessionsController{access}.actions())
	session.Resources(paths.Transfers, tokenParam, TransfersController{access.ApplicationController}.actions())
	if access.MailLinks.Enabled() {
		session.Resources(paths.PasswordResets, tokenParam, PasswordResetsController{access}.actions())
	}

	registration := RegistrationController{AccessController: access}
	root.Resource("first_run", FirstRunsController{registration}.actions())

	invited := InvitedController{registration}
	join := root.Resource(paths.Invitations+"/{"+inviteParam+"}", UsersController{invited}.actions())
	join.Resource(paths.EmailVerification, EmailVerificationsController{invited}.actions())
}
