package paths

import "net/url"

// The router nests both token resources under the singleton session.
// A mail worker builds the same links without constructing a router.
const (
	Invitations       = "join"
	InvitationPrefix  = "/" + Invitations + "/"
	EmailVerification = "email_verification"
	VerificationToken = "verification_token"

	Session        = "session"
	PasswordResets = "password_resets"
	Transfers      = "transfers"

	SessionPath = "/" + Session
	SignIn      = SessionPath + "/new"
	ResetPath   = SessionPath + "/" + PasswordResets
	NewReset    = ResetPath + "/new"
)

func Join(code string) string { return InvitationPrefix + url.PathEscape(code) }

func VerifiedJoin(code, token string) string {
	return Join(code) + "?" + VerificationToken + "=" + url.QueryEscape(token)
}

func SignInFor(email string) string { return SignIn + "?email_address=" + url.QueryEscape(email) }

func Transfer(token string) string {
	return SessionPath + "/" + Transfers + "/" + url.PathEscape(token)
}
func Reset(token string) string { return ResetPath + "/" + url.PathEscape(token) }
