package authentication

import (
	"io/fs"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

const inviteParam = "code"

func Register(root web.Routes, files fs.FS, access AccessController) {
	session := root.Resource(paths.Session, SessionsController{access}.actions(files))
	session.Resources(paths.Transfers, "token", TransfersController{access.ApplicationController}.actions(files))
	if access.MailLinks.Enabled() {
		session.Resources(paths.PasswordResets, "token", PasswordResetsController{access}.actions(files))
	}

	registration := RegistrationController{AccessController: access}
	root.Resource("first_run", FirstRunsController{registration}.actions(files))

	invited := InvitedController{registration}
	join := root.Resource(paths.Invitations+"/{"+inviteParam+"}", UsersController{invited}.actions(files))
	join.Resource(paths.EmailVerification, EmailVerificationsController{invited}.actions(files))
}
