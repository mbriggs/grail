package helpers

import (
	"encoding/base64"
	"net/url"
	"strconv"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

type UserHelper struct{}

func (UserHelper) NameHelp() Translations {
	return Translations{
		English:    "Enter your name",
		Spanish:    "Introduce tu nombre",
		French:     "Entrez votre nom",
		Hindi:      "अपना नाम दर्ज करें",
		German:     "Geben Sie Ihren Namen ein",
		Portuguese: "Insira seu nome",
		Japanese:   "お名前を入力してください",
	}
}

func (UserHelper) EmailHelp() Translations {
	return Translations{
		English:    "Enter your email address",
		Spanish:    "Introduce tu correo electrónico",
		French:     "Entrez votre adresse courriel",
		Hindi:      "अपना ईमेल पता दर्ज करें",
		German:     "Geben Sie Ihre E-Mail-Adresse ein",
		Portuguese: "Insira seu endereço de email",
		Japanese:   "メールアドレスを入力してください",
	}
}

func (UserHelper) ChangePasswordHelp() Translations {
	return Translations{
		English: "Change password", Spanish: "Cambiar contraseña", French: "Changer le mot de passe",
		Hindi: "पासवर्ड बदलें", German: "Passwort ändern", Portuguese: "Alterar senha", Japanese: "パスワードを変更",
	}
}

func (UserHelper) QRPath(link string) string {
	return "/qr_code/" + base64.URLEncoding.EncodeToString([]byte(link))
}

type SharedLink struct {
	ID, URL, Label, Title, Text   string
	Private, Recovery, Regenerate bool
}

type PhotoControl struct {
	Action, Field, Label, Source, Alt, Delete, Remove string
	Logo                                              bool
}

func (UserHelper) InvolvementFrame(id int64) string {
	return "involvement_room_" + strconv.FormatInt(id, 10)
}

func (UserHelper) InvolvementPath(room int64) string {
	return paths.Room(room) + "/involvement"
}

func (UserHelper) InvolvementLabel(mode string) string {
	switch mode {
	case "everything":
		return "Notifying about all messages"
	case "mentions":
		return "Notifying about @ mentions"
	case "nothing":
		return "Notifications are off"
	default:
		return "Notifications are off and room invisible in sidebar"
	}
}

func (UserHelper) SessionPath() string      { return paths.SessionPath }
func (UserHelper) RoomPath(id int64) string { return paths.Room(id) }
func (UserHelper) JoinCodePath() string     { return "/" + paths.JoinCode }
func (UserHelper) ProfilePath() string      { return paths.ProfilePath }
func (UserHelper) UserPath(id int64) string { return web.Paths(paths.UsersPath).Show(id) }

// MailTo escapes the address so a question mark cannot start a mail header
// list.
func (UserHelper) MailTo(address string) string {
	return "mailto:" + url.PathEscape(address)
}

func (UserHelper) SidebarPath() string { return "/" + paths.Me + "/" + paths.Sidebar }

func (UserHelper) UserSuggestionsPath() string  { return "/" + paths.UserSuggestions }
func (UserHelper) EmojiSuggestionsPath() string { return "/" + paths.EmojiSuggestions }

func (UserHelper) SearchesPath() string { return "/" + paths.Searches }

func (h UserHelper) SearchPath(query string) string {
	return h.SearchesPath() + "?" + url.Values{"q": {query}}.Encode()
}
