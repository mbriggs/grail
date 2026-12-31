package accounts

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/mbriggs/grail/publichttp"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/webpush"
)

var ErrPushEndpoint = errors.New("invalid push subscription")

type LookupIP func(context.Context, string, string) ([]netip.Addr, error)

func PushProviders(lookup LookupIP) webpush.Providers {
	return webpush.Providers{
		Domains:  []string{"jmt17.google.com", "fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com", "notify.windows.com"},
		Resolver: publichttp.Transport{LookupNetIP: lookup, Timeout: 5 * time.Second},
	}
}

func (s PushSubscription) Register(ctx context.Context, db record.DB, token string, lookup LookupIP) error {
	if s.P256dhKey == "" || s.AuthKey == "" || len(s.Endpoint) > 4096 || len(s.P256dhKey) > 512 || len(s.AuthKey) > 512 {
		return ErrPushEndpoint
	}
	if _, err := PushProviders(lookup).Resolve(ctx, s.Endpoint); err != nil {
		return ErrPushEndpoint
	}
	// DNS can take seconds. Only reserve the writer after it finishes, then
	// recheck the session and deduplicate concurrent registrations atomically.
	return db.Transaction(ctx, func(tx record.Tx) error {
		user, err := Resume(ctx, tx, token)
		if err != nil {
			return err
		}
		// Whoever used this browser before would otherwise still get messages here.
		others := PushSubscriptions.Where(PushSubscriptions.Endpoint.Eq(s.Endpoint), PushSubscriptions.UserID.Ne(user))
		if _, err := others.DeleteAll(ctx, tx); err != nil {
			return err
		}
		now := time.Now().UnixMicro()
		return upsertPushDevice(ctx, tx, user, s.Endpoint, s.P256dhKey, s.AuthKey, s.UserAgent, now)
	})
}

func Devices(user int64) record.Collection[PushSubscription] {
	return PushSubscriptions.Where(PushSubscriptions.UserID.Eq(user))
}

func Device(user, id int64) record.Collection[PushSubscription] {
	return Devices(user).Where(PushSubscriptions.ID.Eq(id))
}

// Expire ignores stale provider replies after a device re-registers.
func (s PushSubscription) Expire(ctx context.Context, db record.DB) error {
	_, err := Device(s.UserID, s.ID).Where(PushSubscriptions.UpdatedAt.Eq(s.UpdatedAt)).DeleteAll(ctx, db)
	return err
}

func HasDevices(ctx context.Context, db record.DB) (bool, error) {
	return PushSubscriptions.Exists(ctx, db)
}
