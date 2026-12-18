package chat

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

// Profile fields are optional. Empty bio clears it, empty password leaves it alone.
// The session supplies the identity and the credentials checked before locking.
type Profile struct {
	Name, Bio, EmailAddress *string
	Password, Challenge     string
	Avatar                  []byte
}

type SessionRotation struct {
	Token   string
	Revoked []int64
}

func (p Profile) prepare(user User) (User, []byte, error) {
	var issues model.Errors[User]
	if p.Name != nil {
		user.Name = strings.TrimSpace(*p.Name)
		if user.Name == "" || !validText(user.Name) {
			issues.Add(Users.Name, "Enter a name.")
		}
	}
	if p.Bio != nil {
		user.Bio = *p.Bio
		if !validText(user.Bio) {
			issues.Add(Users.Bio, "Bio is invalid.")
		}
	}
	email := user.EmailAddress
	if p.EmailAddress != nil {
		var ok bool
		email, ok = Recipient(*p.EmailAddress)
		if !ok {
			issues.Add(Users.EmailAddress, "Enter a valid email address.")
		}
	}
	if len(p.Password) > 72 {
		issues.Add(model.Field[User, string]("password"), "Use at most 72 bytes.")
	}
	if issues.Len() != 0 {
		return User{}, nil, issues
	}
	if email != user.EmailAddress || p.Password != "" {
		if p.Challenge == "" || len(p.Challenge) > 72 || bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(p.Challenge)) != nil {
			issues.Add(model.Field[User, string]("password_challenge"), "Check your current password.")
			return User{}, nil, issues
		}
		user.EmailAddress = email
	}
	var photo []byte
	if p.Avatar != nil {
		photo = avatarPNG(p.Avatar)
		if photo == nil {
			issues.Add(model.Field[User, []byte]("avatar"), "Avatar is too large or can't be read")
			return User{}, nil, issues
		}
	}
	if p.Password != "" {
		digest, err := bcrypt.GenerateFromPassword([]byte(p.Password), passwordCost())
		if err != nil {
			return User{}, nil, err
		}
		user.PasswordDigest = string(digest)
	}
	return user, photo, nil
}

// Save prepares expensive work before locking. Recheck both the session
// and the credential snapshot after waiting for any concurrent edit.
func (p Profile) Save(ctx context.Context, db record.DB, s Session, d Device) (SessionRotation, error) {
	if s.User == nil || s.User.ID != s.UserID {
		return SessionRotation{}, ErrUnauthorized
	}
	edited, photo, err := p.prepare(*s.User)
	if err != nil {
		return SessionRotation{}, err
	}
	return record.Transaction(ctx, db, func(tx pgx.Tx) (SessionRotation, error) {
		current, err := s.lockProfile(ctx, tx)
		if err != nil {
			return SessionRotation{}, err
		}
		if p.Name != nil {
			current.Name = edited.Name
		}
		if p.Bio != nil {
			current.Bio = edited.Bio
		}
		emailChanged := current.EmailAddress != edited.EmailAddress
		current.EmailAddress, current.PasswordDigest = edited.EmailAddress, edited.PasswordDigest
		saved, err := Users.Save(ctx, tx, current)
		// A trigger can change an address that this edit never wrote.
		if emailChanged && uniqueConflict(err, "users", "users_email_address_key") {
			return SessionRotation{}, ErrRegistered
		}
		if err != nil {
			return SessionRotation{}, err
		}
		if photo != nil {
			_, err = Avatars.UpsertAll(ctx, tx, []record.Row[Avatar]{
				{Avatars.UserID.Set(saved.ID), Avatars.Data.Set(photo)},
			}, record.UpsertOptions[Avatar]{})
			if err != nil {
				return SessionRotation{}, err
			}
		}
		if saved.PasswordDigest == s.User.PasswordDigest {
			return SessionRotation{}, nil
		}
		return rotateSessions(ctx, tx, saved, d)
	})
}

// Lock in the same order for profile updates and avatar removal.
func (s Session) lockProfile(ctx context.Context, tx pgx.Tx) (User, error) {
	current, err := Users.Where(Users.ID.Eq(s.UserID), Users.Status.Eq("active")).ForUpdate().First(ctx, tx)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthorized
	}
	if err != nil {
		return User{}, err
	}
	if current.PasswordDigest != s.User.PasswordDigest || current.EmailAddress != s.User.EmailAddress {
		return User{}, ErrUnauthorized
	}
	_, err = Sessions.Where(Sessions.ID.Eq(s.ID), Sessions.UserID.Eq(current.ID), Sessions.TokenDigest.Eq(s.TokenDigest)).ForUpdate().First(ctx, tx)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUnauthorized
	}
	if err != nil {
		return User{}, err
	}
	return current, nil
}

func (s Session) RemoveAvatar(ctx context.Context, db record.DB) error {
	if s.User == nil || s.User.ID != s.UserID {
		return ErrUnauthorized
	}
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		user, err := s.lockProfile(ctx, tx)
		if err != nil {
			return err
		}
		_, err = Avatars.Where(Avatars.UserID.Eq(user.ID)).DeleteAll(ctx, tx)
		return err
	})
}

func rotateSessions(ctx context.Context, tx pgx.Tx, user User, d Device) (SessionRotation, error) {
	rows, err := tx.Query(ctx, "DELETE FROM sessions WHERE user_id=$1 RETURNING id", user.ID)
	if err != nil {
		return SessionRotation{}, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return SessionRotation{}, err
	}
	token, err := newSession(ctx, tx, user, d)
	return SessionRotation{Token: token, Revoked: ids}, err
}
