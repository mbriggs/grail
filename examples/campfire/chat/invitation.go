package chat

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

var (
	ErrVerify     = errors.New("email verification required")
	ErrRegistered = errors.New("address already registered")
	ErrForbidden  = errors.New("permission denied")
)

func (u User) Administrator() bool { return u.Role == "administrator" && u.Status == "active" }

// Check the actor again under lock before changing the account's settings.
func changeAccount(ctx context.Context, db record.DB, actor User, fields ...record.Assignment[Account]) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		current, err := Users.Where(Users.ID.Eq(actor.ID)).ForShare().First(ctx, tx)
		if err != nil {
			return err
		}
		if !current.Administrator() {
			return ErrForbidden
		}
		_, err = Accounts.Update(ctx, tx, 1, fields...)
		return err
	})
}

func ResetJoinCode(ctx context.Context, db record.DB, actor User) error {
	code, err := joinCode()
	if err != nil {
		return err
	}
	return changeAccount(ctx, db, actor, Accounts.JoinCode.Set(code))
}

type Settings struct {
	VerifyEmail, RestrictRooms, RestrictEmoji *bool
}

func (s Settings) Apply(ctx context.Context, db record.DB, actor User) error {
	var changes []record.Assignment[Account]
	if s.VerifyEmail != nil {
		changes = append(changes, Accounts.VerifyEmailAddresses.Set(*s.VerifyEmail))
	}
	if s.RestrictRooms != nil {
		changes = append(changes, Accounts.RestrictRoomCreationToAdministrators.Set(*s.RestrictRooms))
	}
	if s.RestrictEmoji != nil {
		changes = append(changes, Accounts.RestrictCustomEmojiToAdministrators.Set(*s.RestrictEmoji))
	}
	if len(changes) == 0 {
		return ErrForbidden
	}
	return changeAccount(ctx, db, actor, changes...)
}

type Invitations struct {
	DB           record.DB
	MailDisabled bool
}

func (i Invitations) Lookup(ctx context.Context, code string) (Account, error) {
	return Accounts.Where(Accounts.JoinCode.Eq(code)).First(ctx, i.DB)
}

func (i Invitations) RequiresEmail(a Account) bool {
	return a.VerifyEmailAddresses && !i.MailDisabled
}

// Bind the capability to this invitation. Replacing the code invalidates
// both pending requests and previously delivered links.
func verificationKey(code, token string) string {
	return tokenDigest("join:" + code + ":" + token)
}

func (i Invitations) Address(ctx context.Context, a Account, token string) (string, error) {
	if !i.RequiresEmail(a) {
		return "", nil
	}
	if token == "" {
		return "", ErrVerify
	}
	v := EmailVerifications
	q := v.Where(v.TokenDigest.Eq(verificationKey(a.JoinCode, token)),
		v.ExpiresAt.Expr().GtExpr(arel.ClockTimestamp[*EmailVerification]()))
	email, err := record.Pick(ctx, i.DB, v.EmailAddress.SelectFrom(q))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrVerify
	}
	return email, err
}

// Join resolves the verified address before validation. During the write
// recheck the code and verification policy after potentially expensive bcrypt.
func (i Invitations) Join(ctx context.Context, code, token string, r Registration, d Device) (string, error) {
	a, err := i.Lookup(ctx, code)
	if err != nil {
		return "", err
	}
	if i.RequiresEmail(a) {
		r.EmailAddress, err = i.Address(ctx, a, token)
		if err != nil {
			return "", err
		}
	}
	p, err := r.prepare()
	if err != nil {
		return "", err
	}
	return record.Transaction(ctx, i.DB, func(tx pgx.Tx) (string, error) {
		current, err := Accounts.Where(Accounts.JoinCode.Eq(code)).ForShare().First(ctx, tx)
		if err != nil {
			return "", err
		}
		if i.RequiresEmail(current) {
			if token == "" {
				return "", ErrVerify
			}
			// RETURNING checks expiry after any row lock wait. Rejecting the signup rolls back the deletion.
			var live bool
			err := tx.QueryRow(ctx, `DELETE FROM email_verifications
 WHERE token_digest=$1 AND email_address=$2 RETURNING expires_at>clock_timestamp()`,
				verificationKey(code, token), p.email).Scan(&live)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && !live {
				return "", ErrVerify
			}
			if err != nil {
				return "", err
			}
		}
		user, err := p.create(ctx, tx, "member")
		if err != nil {
			if uniqueConflict(err, "users", "users_email_address_key") {
				return "", ErrRegistered
			}
			return "", err
		}
		open := Rooms.Where(Rooms.Kind.Eq("open")).Query().Project(Rooms.ID, arel.Bind[*Room](user.ID))
		grant := arel.Insert[*Membership]("public", "memberships").FromSelect(open, Memberships.RoomID, Memberships.UserID)
		if _, err := record.Exec(ctx, tx, grant); err != nil {
			return "", err
		}
		return newSession(ctx, tx, user, d)
	})
}
