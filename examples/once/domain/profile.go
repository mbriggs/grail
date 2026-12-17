package domain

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
	Shared, Directs              []DirectoryEntry
}

func ProfileFor(ctx context.Context, db *sql.DB, user int64) (Profile, error) {
	var p Profile
	var avatar avatarLink
	err := sqlite.ScanRow(ctx, db, `SELECT u.name,coalesce(u.email_address,''),u.bio,`+avatarFields+
		` FROM users u`+avatarJoins+` WHERE u.id=? AND u.status='active'`,
		[]any{user}, &p.Name, &p.Email, &p.Bio, &avatar.secret, &avatar.version)
	if err != nil {
		return Profile{}, err
	}
	p.Avatar = avatar.version.Valid
	p.AvatarPath, err = avatar.path(user, p.Name)
	if err != nil {
		return Profile{}, err
	}
	rooms, err := directory(ctx, db, user, " ORDER BY lower(r.name),r.id")
	if err != nil {
		return Profile{}, err
	}
	for _, room := range rooms {
		if room.Shared() {
			p.Shared = append(p.Shared, room)
		} else {
			p.Directs = append(p.Directs, room)
		}
	}
	return p, nil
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
	if edit.Name != nil && strings.TrimSpace(*edit.Name) == "" {
		return "", ErrProfile
	}
	if email != user.Email() || edit.Password != "" {
		if len(edit.Challenge) > 72 || bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(edit.Challenge)) != nil {
			return "", ErrChallenge
		}
	}
	var hash []byte
	if edit.Password != "" {
		if len(edit.Password) > 72 || strings.TrimSpace(edit.Password) == "" {
			return "", ErrPassword
		}
		hash, err = bcrypt.GenerateFromPassword([]byte(edit.Password), bcrypt.DefaultCost)
		if err != nil {
			return "", err
		}
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		current, err := Resume(ctx, tx, token)
		if err != nil {
			return "", err
		}
		if current != id {
			return "", ErrUnauthorized
		}
		if email != "" && email != user.Email() {
			taken, err := Users.Where(Users.EmailAddress.Eq(email)).Exists(ctx, tx)
			if err != nil {
				return "", err
			}
			if taken {
				return "", ErrRegistered
			}
		}
		var digest string
		err = tx.QueryRowContext(ctx, `UPDATE users SET name=coalesce(?,name),bio=coalesce(?,bio),
 email_address=?,password_digest=coalesce(nullif(?,''),password_digest)
 WHERE id=? AND email_address IS ? AND password_digest=? RETURNING password_digest`, edit.Name, edit.Bio, optionalEmail(email), string(hash), id, user.EmailAddress, user.PasswordDigest).Scan(&digest)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrUnauthorized
		}
		if err != nil {
			return "", err
		}
		if err := saveAvatar(ctx, tx, id, edit.Avatar); err != nil {
			return "", err
		}
		if hash == nil {
			return "", nil
		}
		user.PasswordDigest, user.EmailAddress = digest, optionalEmail(email)
		return replaceSessions(ctx, db, tx, user)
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
