package authentication

import (
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

const inviteParam = "code"

func Register(root web.Routes, access AccessController) {
	session := root.Resource(paths.Session, SessionsController{access}.actions())
	session.Resources(paths.Transfers, "token", TransfersController{access.ApplicationController}.actions())
	if access.MailLinks.Enabled() {
		session.Resources(paths.PasswordResets, "token", PasswordResetsController{access}.actions())
	}

	registration := RegistrationController{AccessController: access}
	root.Resource("first_run", FirstRunsController{registration}.actions())

	invited := InvitedController{registration}
	join := root.Resource(paths.Invitations+"/{"+inviteParam+"}", UsersController{invited}.actions())
	join.Resource(paths.EmailVerification, EmailVerificationsController{invited}.actions())
}
