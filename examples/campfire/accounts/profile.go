package accounts

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"golang.org/x/crypto/bcrypt"
)

type Profile struct {
	Name, Email, Bio, AvatarPath string
	Avatar                       bool
}

func (v Viewer) Profile(ctx context.Context, db sqlite.DB) (Profile, error) {
	row, err := readProfile(ctx, db, v.UserID)
	if err != nil {
		return Profile{}, err
	}
	avatar := NewAvatarLink(row.Secret, row.Version)
	p := Profile{Name: row.Name, Email: row.Email, Bio: row.Bio, Avatar: row.Version != nil}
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
		if token == "" {
			return "", ErrUnauthorized
		}
		current, err := sessionMatches(ctx, tx, TokenDigest(token), time.Now().Unix(), user.ID, before.EmailAddress, before.PasswordDigest)
		if err != nil {
			return "", sessionError(err)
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
	return upsertAvatar(ctx, tx, id, data)
}
