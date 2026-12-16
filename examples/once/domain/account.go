package domain

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A nil field leaves that setting alone, including when another
// administrator changed it since the form was rendered.
type Settings struct {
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
 restrict_room_creation=coalesce(?,restrict_room_creation),
 restrict_custom_emoji_to_administrators=coalesce(?,restrict_custom_emoji_to_administrators) WHERE id=1
 AND EXISTS(SELECT 1 FROM users WHERE id=? AND role='administrator' AND status='active')`, edit.Name, edit.VerifyEmailAddresses, edit.RestrictRoomCreation, edit.RestrictEmoji, user))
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
	Name, JoinCode, LogoVersion                                      string
	Admin, VerifyEmailAddresses, RestrictRoomCreation, RestrictEmoji bool
}

func SettingsFor(ctx context.Context, db *sql.DB, viewer int64) (AccountDetails, error) {
	var a AccountDetails
	err := db.QueryRowContext(ctx, `SELECT a.name,i.code,coalesce(l.version,''),u.role='administrator',
 a.verify_email_addresses,a.restrict_room_creation,a.restrict_custom_emoji_to_administrators
 FROM accounts a JOIN invitations i ON i.account_id=a.id
 JOIN users u ON u.id=? AND u.status='active'
 LEFT JOIN logos l ON l.account_id=a.id WHERE a.id=1`, viewer).
		Scan(&a.Name, &a.JoinCode, &a.LogoVersion, &a.Admin, &a.VerifyEmailAddresses, &a.RestrictRoomCreation, &a.RestrictEmoji)
	return a, err
}
