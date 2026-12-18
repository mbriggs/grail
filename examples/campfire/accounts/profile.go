package accounts

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/mbriggs/grail/record/sqlite"
	"golang.org/x/crypto/bcrypt"
)

type Profile struct {
	Name, Email, Bio, AvatarPath string
	Avatar                       bool
}

func (v Viewer) Profile(ctx context.Context, db sqlite.DB) (Profile, error) {
	var p Profile
	var avatar AvatarLink
	err := sqlite.ScanRow(ctx, db, `SELECT u.name,coalesce(u.email_address,''),u.bio,`+AvatarFields+
		` FROM users u`+AvatarJoins+` WHERE u.id=? AND u.status='active'`,
		[]any{v.UserID}, &p.Name, &p.Email, &p.Bio, &avatar.Secret, &avatar.Version)
	if err != nil {
		return Profile{}, err
	}
	p.Avatar = avatar.Version.Valid
	p.AvatarPath, err = avatar.Path(v.UserID, p.Name)
	return p, err
}

type ProfileEdit struct {
	Name      *string `db:"name"`
	Email     *string `db:"email_address"`
	Bio       *string `db:"bio"`
	Password  string  `db:"password"`
	Challenge string  `db:"password_challenge"`
	Avatar    []byte
}

var ErrChallenge = errors.New("That isn't your current password.")
var ErrProfile = errors.New("Check your name and email address.")

// UpdateProfile authenticates the proposed change against the old digest.
// Keep bcrypt outside the writer lock, then fence the save with the session
// and both credential values read before bcrypt.
func UpdateProfile(ctx context.Context, db *sql.DB, id int64, token string, edit ProfileEdit) (string, error) {
	user, err := activePeople().Where(Users.ID.Eq(id)).First(ctx, db)
	if err != nil {
		return "", err
	}
	email := user.Email()
	if edit.Email != nil {
		email, err = NormalizeEmail(*edit.Email)
		if err != nil {
			return "", ErrProfile
		}
	}
	if edit.Name != nil {
		if strings.TrimSpace(*edit.Name) == "" {
			return "", ErrProfile
		}
		user.Name = *edit.Name
	}
	if edit.Bio != nil {
		user.Bio = *edit.Bio
	}
	if email != user.Email() || edit.Password != "" {
		if len(edit.Challenge) > 72 || bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(edit.Challenge)) != nil {
			return "", ErrChallenge
		}
	}
	user.EmailAddress = optionalEmail(email)
	if edit.Password != "" {
		hash, err := passwordDigest(edit.Password)
		if err != nil {
			return "", err
		}
		user.PasswordDigest = string(hash)
	}
	return user.saveProfile(ctx, db, token, edit.Avatar)
}

func (user User) saveProfile(ctx context.Context, db *sql.DB, token string, avatar []byte) (string, error) {
	before, ok := Users.Original(user)
	if !ok {
		return "", ErrUnauthorized
	}
	changes := Users.Changes(user)
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		var current bool
		err := resume(ctx, tx, token, "user_id=? AND email_address IS ? AND password_digest=?",
			[]any{user.ID, before.EmailAddress, before.PasswordDigest}, &current)
		if err != nil {
			return "", err
		}
		if !current {
			return "", ErrUnauthorized
		}
		if user.EmailAddress != nil && changes.Changed(Users.EmailAddress) {
			taken, err := Users.Where(Users.EmailAddress.Eq(user.Email())).Exists(ctx, tx)
			if err != nil {
				return "", err
			}
			if taken {
				return "", ErrRegistered
			}
		}
		if changes.Any() {
			if _, err := Users.Save(ctx, tx, user); err != nil {
				return "", err
			}
		}
		if err := saveAvatar(ctx, tx, user.ID, avatar); err != nil {
			return "", err
		}
		if !changes.Changed(Users.PasswordDigest) {
			return "", nil
		}
		if err := revokeSessions(ctx, db, tx, user.ID); err != nil {
			return "", err
		}
		return issueSession(ctx, tx, user, "")
	})
}

func saveAvatar(ctx context.Context, tx *sqlite.Tx, id int64, data []byte) error {
	if data == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO avatars(user_id,data,version) VALUES(?,?,random())
 ON CONFLICT(user_id) DO UPDATE SET data=excluded.data,version=excluded.version`, id, data)
	return err
}
