package accounts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mbriggs/grail/record/sqlite"
)

// Settings describes an account edit. Nil fields keep their current values,
// including changes another administrator made since the form was rendered.
type Settings struct {
	VoiceNotesEnabled    *bool   `db:"voice_notes_enabled"`
	RestrictEmoji        *bool   `db:"restrict_custom_emoji_to_administrators"`
	Name                 *string `db:"name"`
	VerifyEmailAddresses *bool   `db:"verify_email_addresses"`
	RestrictRoomCreation *bool   `db:"restrict_room_creation"`
}

// validationMessage is feedback for the person editing an account.
type validationMessage string

func (m validationMessage) Error() string { return string(m) }

const ErrAccountName validationMessage = "Enter a single-line account name of up to 200 bytes."

// UpdateSettings validates the account name before saving it. The name also
// appears in verification email subjects.
func UpdateSettings(ctx context.Context, db *sql.DB, user int64, edit Settings) error {
	if edit.Name != nil {
		name := *edit.Name
		if strings.TrimSpace(name) == "" || len(name) > 200 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
			return ErrAccountName
		}
	}
	return accountChange(updateSettings(ctx, sqlite.Wrap(db), edit, user))
}

func accountChange(n int64, err error) error {
	if err == nil && n == 0 {
		return ErrForbidden
	}
	return err
}

// AccountDetails reads the settings header without fetching the logo blobs,
// password digest or user profile.
type AccountDetails struct {
	Name, JoinCode                                                                      string
	Admin, VoiceNotesEnabled, VerifyEmailAddresses, RestrictRoomCreation, RestrictEmoji bool
}

func (v Viewer) AccountSettings(ctx context.Context, db *sql.DB) (AccountDetails, error) {
	return accountSettings(ctx, sqlite.Wrap(db), v.Administrator, v.UserID)
}

// SetStyles checks authority in the write, even if the administrator
// lost access after the request filter ran.
func SetStyles(ctx context.Context, db *sql.DB, user int64, css string) error {
	version := ""
	if strings.TrimSpace(css) != "" {
		version = fmt.Sprintf("%x", sha256.Sum256([]byte(css)))
	}
	return accountChange(upsertStyles(ctx, sqlite.Wrap(db), version, css, user))
}

func Styles(ctx context.Context, db *sql.DB) (string, error) {
	return readStyles(ctx, sqlite.Wrap(db))
}

// Branding identifies the public assets for a single page render.
type Branding struct {
	LogoVersion, StylesVersion string
}

// LoginPage reads only public branding and setup state, even before the first account exists.
type LoginPage struct {
	Branding
	Name                           string
	HasUsers, VerifyEmailAddresses bool
}

func SignInPage(ctx context.Context, db *sql.DB) (LoginPage, error) {
	row, err := signInPage(ctx, sqlite.Wrap(db))
	return LoginPage{Name: row.Name, HasUsers: row.HasUsers, Branding: Branding{LogoVersion: row.LogoVersion, StylesVersion: row.StylesVersion}}, err
}
