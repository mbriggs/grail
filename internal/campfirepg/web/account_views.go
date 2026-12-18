package web

import (
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/web"
	"net/http"
)

type signupData struct{ JoinPath, VerificationToken, Name, Email, Alert string }
type inviteData struct {
	InviteURL, Alert                                               string
	Admin, VerifyEmail, RestrictRooms, RestrictEmoji, MailDisabled bool
}
type emojiOption struct {
	ID          int64
	Name, Token string
}
type emojiData struct {
	Viewer      chat.User
	Emojis      []chat.Emoji
	CanCreate   bool
	Name, Alert string
}

const (
	setupView         web.View[*ApplicationController, signupData]      = "setup.html.grail"
	verifyView        web.View[*ApplicationController, signupData]      = "verify.html.grail"
	inviteView        web.View[*ApplicationController, inviteData]      = "invite.html.grail"
	emojisView        web.View[*ApplicationController, emojiData]       = "emojis.html.grail"
	emojiOptionsView  web.View[*ApplicationController, []emojiOption]   = "emoji_options.html.grail"
	personOptionsView web.View[*ApplicationController, []personOption]  = "person_options.html.grail"
	involvementView   web.View[*ApplicationController, involvementData] = "involvement.html.grail"
	requestResetView  web.View[*ApplicationController, string]          = "request_reset.html.grail"
	resetPasswordView web.View[*ApplicationController, struct{}]        = "reset_password.html.grail"
)

var accountViews = mustViews(web.LoadViews(viewTemplates(),
	setupView,
	verifyView,
	inviteView,
	emojisView,
	emojiOptionsView,
	personOptionsView,
	involvementView,
	requestResetView,
	resetPasswordView,
))

func renderAccount[D any](w http.ResponseWriter, r *http.Request, status int, entry web.View[*ApplicationController, D], data D) {
	var c ApplicationController
	c.Request = r
	err := web.Send(r.Context(), w, func(out http.ResponseWriter) error {
		out.Header().Set("Content-Type", "text/html; charset=utf-8")
		out.WriteHeader(status)
		return entry.Execute(out, accountViews.Snapshot(), &c, data)
	})
	if err != nil {
		web.Failure(w, r, err)
	}
}

type involvementData struct{ chat.RoomNotifications }

func (d involvementData) Selected(choice string) bool { return d.Involvement == choice }
func (involvementData) Label(choice string) string {
	switch choice {
	case "everything":
		return "All messages"
	case "mentions":
		return "Mentions only"
	case "nothing":
		return "Off"
	default:
		return "Off and hide from sidebar"
	}
}
