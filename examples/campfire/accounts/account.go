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
	return accountChange(db.ExecContext(ctx, `UPDATE accounts SET
 name=coalesce(?,name), verify_email_addresses=coalesce(?,verify_email_addresses),
 voice_notes_enabled=coalesce(?,voice_notes_enabled),
 restrict_room_creation=coalesce(?,restrict_room_creation),
 restrict_custom_emoji_to_administrators=coalesce(?,restrict_custom_emoji_to_administrators) WHERE id=1
 AND EXISTS(SELECT 1 FROM users WHERE id=? AND role='administrator' AND status='active')`, edit.Name, edit.VerifyEmailAddresses, edit.VoiceNotesEnabled, edit.RestrictRoomCreation, edit.RestrictEmoji, user))
}

func accountChange(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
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
	var a AccountDetails
	err := db.QueryRowContext(ctx, `SELECT a.name,i.code,? AND u.role='administrator',
 a.voice_notes_enabled,a.verify_email_addresses,a.restrict_room_creation,a.restrict_custom_emoji_to_administrators
 FROM accounts a JOIN invitations i ON i.account_id=a.id
 JOIN users u ON u.id=? AND u.status='active' WHERE a.id=1`, v.Administrator, v.UserID).
		Scan(&a.Name, &a.JoinCode, &a.Admin, &a.VoiceNotesEnabled, &a.VerifyEmailAddresses, &a.RestrictRoomCreation, &a.RestrictEmoji)
	return a, err
}

// SetStyles checks authority in the write, even if the administrator
// lost access after the request filter ran.
func SetStyles(ctx context.Context, db *sql.DB, user int64, css string) error {
	version := ""
	if strings.TrimSpace(css) != "" {
		version = fmt.Sprintf("%x", sha256.Sum256([]byte(css)))
	}
	return accountChange(db.ExecContext(ctx, `INSERT INTO custom_styles(account_id,version,css)
 SELECT 1,?,? FROM users WHERE id=? AND role='administrator' AND status='active'
 ON CONFLICT(account_id) DO UPDATE SET version=excluded.version,css=excluded.css`, version, css, user))
}

func Styles(ctx context.Context, db *sql.DB) (string, error) {
	var css string
	err := db.QueryRowContext(ctx, "SELECT coalesce((SELECT css FROM custom_styles WHERE account_id=1),'')").Scan(&css)
	return css, err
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
	var page LoginPage
	err := db.QueryRowContext(ctx, `SELECT coalesce((SELECT name FROM accounts WHERE id=1),''),
 `+brandingColumns+`,
 EXISTS(SELECT 1 FROM users)`).Scan(&page.Name, &page.LogoVersion, &page.StylesVersion, &page.HasUsers)
	return page, err
}

const logoVersion = "coalesce((SELECT version FROM logos WHERE account_id=1),'')"
const brandingColumns = logoVersion + ",coalesce((SELECT version FROM custom_styles WHERE account_id=1),'')"
