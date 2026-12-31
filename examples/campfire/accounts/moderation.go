package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/netip"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

type deviceKey struct{}
type device struct{ address, agent string }

// WithDevice records the user agent and a public address. Private addresses
// may be shared across networks.
func WithDevice(ctx context.Context, address, agent string) context.Context {
	d := device{address: publicAddress(address), agent: strings.ToValidUTF8(strings.ReplaceAll(agent, "\x00", ""), "")}
	return context.WithValue(ctx, deviceKey{}, d)
}

func publicAddress(address string) string {
	ip, _ := netip.ParseAddr(address)
	ip = ip.Unmap()
	if ip.IsGlobalUnicast() && !ip.IsPrivate() && ip.Zone() == "" {
		return ip.String()
	}
	return ""
}

// banned is what a ban on an address covers: the address, or for IPv6 its /64 network, since
// one person usually has all of that. It is empty for an address that isn't public.
func banned(address string) string {
	ip, err := netip.ParseAddr(publicAddress(address))
	switch {
	case err != nil:
		return ""
	case ip.Is4():
		return ip.String()
	}
	return netip.PrefixFrom(ip, 64).Masked().String()
}

func AddressBlocked(ctx context.Context, db record.DB) (bool, error) {
	d, _ := ctx.Value(deviceKey{}).(device)
	if d.address == "" {
		return false, nil
	}
	return Bans.Where(Bans.IPAddress.Eq(banned(d.address))).Exists(ctx, db)
}

type Removal struct{ User, Through int64 }

const Removals job.Queue[Removal] = "users.remove_banned_content"

// SetBan serializes the administrator check, session revocation and cleanup
// boundary with message writes. A later unban never restores old sessions.
func SetBan(ctx context.Context, store events.Store, actor, user int64, ban bool) error {
	return Administer(ctx, store.DB, actor, func(tx record.Tx) error {
		if actor == user {
			return ErrForbidden
		}
		target := Users.Where(Users.ID.Eq(user), Users.Status.Ne("deactivated"), Users.Role.Ne("bot"))
		status := "active"
		if ban {
			status = "banned"
		}
		n, err := target.UpdateAll(ctx, tx, Users.Status.Set(status))
		if err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		if !ban {
			_, deleteAllErr := Bans.Where(Bans.UserID.Eq(user)).DeleteAll(ctx, tx)
			return deleteAllErr
		}
		if banSessionsErr := banSessions(ctx, tx, user); banSessionsErr != nil {
			return banSessionsErr
		}
		if disconnectErr := RemoteUser(user).Disconnect(ctx, store.In(tx).Log(), false); disconnectErr != nil {
			return disconnectErr
		}
		through, err := lastMessageID(ctx, tx, user)
		if err != nil {
			return err
		}
		return Removals.Enqueue(ctx, tx, Removal{User: user, Through: through})
	})
}

// Recheck stored addresses as well as incoming requests. Revoke all sessions
// even if none has a public address. Push subscriptions survive an unban. The administrator
// can share a network with the person, and a ban there would stop their own writes.
func banSessions(ctx context.Context, tx record.Tx, user int64) error {
	addresses, err := revokeUserSessions(ctx, tx, user)
	if err != nil || len(addresses) == 0 {
		return err
	}
	own, _ := ctx.Value(deviceKey{}).(device)
	for i, address := range addresses {
		if addresses[i] = banned(address); addresses[i] == banned(own.address) {
			addresses[i] = ""
		}
	}
	return banAddresses(ctx, tx, user, addresses)
}

// Administer checks privileges in the same transaction as the change.
// Concurrent demotions must leave at least one active administrator.
func Administer(ctx context.Context, db record.DB, actor int64, change func(record.Tx) error) error {
	return db.Transaction(ctx, func(tx record.Tx) error {
		admins := activePeople().Where(Users.Role.Eq("administrator"))
		authorized, err := admins.Where(Users.ID.Eq(actor)).Exists(ctx, tx)
		if err != nil {
			return err
		}
		if !authorized {
			return ErrForbidden
		}
		if changeErr := change(tx); changeErr != nil {
			return changeErr
		}
		remain, err := admins.Exists(ctx, tx)
		if err == nil && !remain {
			return ErrForbidden
		}
		return err
	})
}

func ChangeRole(ctx context.Context, db record.DB, actor, user int64, role string) error {
	return Administer(ctx, db, actor, func(tx record.Tx) error {
		if role != "member" && role != "administrator" {
			return ErrForbidden
		}
		n, err := activePeople().Where(Users.ID.Eq(user)).UpdateAll(ctx, tx, Users.Role.Set(role))
		if err == nil && n == 0 {
			return sql.ErrNoRows
		}
		return err
	})
}

func Deactivate(ctx context.Context, store events.Store, actor, user int64) error {
	return Administer(ctx, store.DB, actor, func(tx record.Tx) error {
		person, err := activePeople().Where(Users.ID.Eq(user)).First(ctx, tx)
		if err != nil {
			return err
		}
		return deactivate(ctx, store.In(tx), *person)
	})
}

func deactivate(ctx context.Context, w events.Write, person User) error {
	tx := w.Tx
	user := person.ID
	if err := signOutAll(ctx, tx, user); err != nil {
		return err
	}
	if err := RemoteUser(user).Disconnect(ctx, w.Log(), false); err != nil {
		return err
	}
	if err := leaveSharedRooms(ctx, tx, user); err != nil {
		return err
	}
	if err := ClearSearches(ctx, tx, user); err != nil {
		return err
	}
	person.Status = "deactivated"
	if person.EmailAddress != nil {
		person.EmailAddress = new(strings.Replace(person.Email(), "@", "-deactivated-"+rand.Text()+"@", 1))
	}
	_, err := Users.Save(ctx, tx, person)
	return err
}
