package accounts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A nil field leaves that setting alone, including when another
// administrator changed it since the form was rendered.
type Settings struct {
	VoiceNotesEnabled    *bool   `db:"voice_notes_enabled"`
	RestrictEmoji        *bool   `db:"restrict_custom_emoji_to_administrators"`
	Name                 *string `db:"name"`
	VerifyEmailAddresses *bool   `db:"verify_email_addresses"`
	RestrictRoomCreation *bool   `db:"restrict_room_creation"`
}

var ErrAccountName = errors.New("Enter a single-line account name of up to 200 bytes.")

// The account name also appears in verification email subjects.
func UpdateSettings(ctx context.Context, db *sql.DB, user int64, edit Settings) error {
	if edit.Name != nil {
		name := *edit.Name
		if strings.TrimSpace(name) == "" || len(name) > 200 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
			return ErrAccountName
		}
	}
	return accountChange(updateSettings(ctx, db, edit.Name, edit.VerifyEmailAddresses, edit.VoiceNotesEnabled, edit.RestrictRoomCreation, edit.RestrictEmoji, user))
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
	return accountSettings(ctx, db, v.Administrator, v.UserID)
}

// SetStyles checks authority in the write, even if the administrator
// lost access after the request filter ran.
func SetStyles(ctx context.Context, db *sql.DB, user int64, css string) error {
	version := ""
	if strings.TrimSpace(css) != "" {
		version = fmt.Sprintf("%x", sha256.Sum256([]byte(css)))
	}
	return accountChange(upsertStyles(ctx, db, version, css, user))
}

func Styles(ctx context.Context, db *sql.DB) (string, error) {
	return readStyles(ctx, db)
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
	row, err := signInPage(ctx, db)
	return LoginPage{Name: row.Name, HasUsers: row.HasUsers, Branding: Branding{LogoVersion: row.LogoVersion, StylesVersion: row.StylesVersion}}, err
}
