package chat

import (
	"context"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	"grail/model"
)

func validText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func ValidEmail(email string) bool {
	a, err := mail.ParseAddress(email)
	return err == nil && a.Address == email && validText(email) && !strings.ContainsAny(email, "\r\n")
}

type Registration struct {
	Name, EmailAddress, Password string
	Avatar                       []byte
}

const (
	nameField     = model.Field[Registration, string]("name")
	emailField    = model.Field[Registration, string]("email_address")
	passwordField = model.Field[Registration, string]("password")
	avatarField   = model.Field[Registration, []byte]("avatar")
)

func (r Registration) Validate() model.Errors[Registration] {
	var errs model.Errors[Registration]
	errs.Require(nameField, r.Name, "Name can't be blank")
	if !validText(r.Name) {
		errs.Add(nameField, "Name is invalid")
	}
	email := strings.TrimSpace(r.EmailAddress)
	if !ValidEmail(email) {
		errs.Add(emailField, "Email address is invalid")
	}
	if len(r.Password) == 0 || len(r.Password) > 72 {
		errs.Add(passwordField, "Use a password of 1 to 72 bytes")
	}
	return errs
}

// Complete image processing and password hashing before taking database locks.
type preparedUser struct {
	name, email, digest string
	photo               []byte
}

// PasswordCost controls the bcrypt cost used when hashing passwords.
// Values below bcrypt.MinCost fall back to bcrypt.DefaultCost.
var PasswordCost = bcrypt.DefaultCost

func passwordCost() int {
	if PasswordCost < bcrypt.MinCost {
		return bcrypt.DefaultCost
	}
	return PasswordCost
}

func (r Registration) prepare() (preparedUser, error) {
	if err := r.Validate().Err(); err != nil {
		return preparedUser{}, err
	}
	var photo []byte
	if r.Avatar != nil {
		var err error
		photo, err = avatarPNG(r.Avatar)
		if err != nil {
			var errs model.Errors[Registration]
			errs.Add(avatarField, "Avatar is too large or can't be read")
			return preparedUser{}, errs.Err()
		}
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(r.Password), passwordCost())
	if err != nil {
		return preparedUser{}, err
	}
	return preparedUser{strings.TrimSpace(r.Name), normalize(r.EmailAddress), string(digest), photo}, nil
}

func (p preparedUser) create(ctx context.Context, tx pgx.Tx, role string) (User, error) {
	user, err := Users.Create(ctx, tx,
		Users.Name.Set(p.name),
		Users.EmailAddress.Set(p.email),
		Users.PasswordDigest.Set(p.digest),
		Users.Role.Set(role),
	)
	if err != nil {
		return User{}, err
	}
	if p.photo != nil {
		if _, err := Avatars.Create(ctx, tx, Avatars.UserID.Set(user.ID), Avatars.Data.Set(p.photo)); err != nil {
			return User{}, err
		}
	}
	return user, nil
}
