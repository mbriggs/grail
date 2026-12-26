package accounts

import (
	"context"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"golang.org/x/crypto/bcrypt"
)

type Profile struct {
	Name, Email, Bio, AvatarPath string
	Avatar                       bool
}

func (v Viewer) Profile(ctx context.Context, db record.DB) (Profile, error) {
	row, err := readProfile(ctx, db, v.UserID)
	if err != nil {
		return Profile{}, err
	}
	p := Profile{Name: row.Name, Email: row.Email, Bio: row.Bio, Avatar: row.Version != nil}
	p.AvatarPath, err = AvatarPath(row.Secret, row.Version, v.UserID, p.Name)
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

const (
	ErrChallenge validationMessage = "That isn't your current password."
	ErrProfile   validationMessage = "Check your name and email address."
)

// UpdateProfile authenticates the proposed change against the old digest.
// Keep bcrypt outside the writer lock, then fence the save with the session
// and both credential values read before bcrypt.
func UpdateProfile(ctx context.Context, store events.Store, id int64, token string, edit ProfileEdit) (string, error) {
	user, err := activePeople().Where(Users.ID.Eq(id)).First(ctx, store.DB)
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
	user.EmailAddress = model.Optional(email)
	if edit.Password != "" {
		hash, err := passwordDigest(edit.Password)
		if err != nil {
			return "", err
		}
		user.PasswordDigest = string(hash)
	}
	return user.saveProfile(ctx, store, token, edit.Avatar)
}

func (u User) saveProfile(ctx context.Context, store events.Store, token string, avatar []byte) (string, error) {
	before, ok := Users.Original(u)
	if !ok {
		return "", ErrUnauthorized
	}
	changes := Users.Changes(u)
	return record.Transaction(ctx, store.DB, func(tx record.Tx) (string, error) {
		if token == "" {
			return "", ErrUnauthorized
		}
		current, err := sessionMatches(ctx, tx, TokenDigest(token), time.Now().Unix(), u.ID, before.EmailAddress, before.PasswordDigest)
		if err != nil {
			return "", sessionError(err)
		}
		if !current {
			return "", ErrUnauthorized
		}
		if u.EmailAddress != nil && changes.Changed(Users.EmailAddress) {
			taken, err := Users.Where(Users.EmailAddress.Eq(u.Email())).Exists(ctx, tx)
			if err != nil {
				return "", err
			}
			if taken {
				return "", ErrRegistered
			}
		}
		if changes.Any() {
			if _, err := Users.Save(ctx, tx, u); err != nil {
				return "", err
			}
		}
		if err := saveAvatar(ctx, tx, u.ID, avatar); err != nil {
			return "", err
		}
		if !changes.Changed(Users.PasswordDigest) {
			return "", nil
		}
		if err := revokeSessions(ctx, store, tx, u.ID); err != nil {
			return "", err
		}
		return issueSession(ctx, tx, u, "")
	})
}

func saveAvatar(ctx context.Context, tx record.Tx, id int64, data []byte) error {
	if data == nil {
		return nil
	}
	return upsertAvatar(ctx, tx, id, data)
}
