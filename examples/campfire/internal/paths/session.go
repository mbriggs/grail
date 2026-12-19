package paths

import "net/url"

// The router nests both token resources under the singleton session.
// A mail worker builds the same links without constructing a router.
const (
	Session        = "session"
	PasswordResets = "password_resets"
	Transfers      = "transfers"

	SessionPath = "/" + Session
	SignIn      = SessionPath + "/new"
	ResetPath   = SessionPath + "/" + PasswordResets
	NewReset    = ResetPath + "/new"
)

func SignInFor(email string) string { return SignIn + "?email_address=" + url.QueryEscape(email) }

func Transfer(token string) string { return SessionPath + "/" + Transfers + "/" + token }
func Reset(token string) string    { return ResetPath + "/" + token }
