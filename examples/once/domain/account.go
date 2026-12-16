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
 restrict_room_creation=coalesce(?,restrict_room_creation) WHERE id=1
 AND EXISTS(SELECT 1 FROM users WHERE id=? AND role='administrator' AND status='active')`, edit.Name, edit.VerifyEmailAddresses, edit.RestrictRoomCreation, user))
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
