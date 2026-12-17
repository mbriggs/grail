package main

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/webpush"
)

// pushMessages signs notifications with the same identity the browser
// subscribed to. The private key stays in the delivery worker.
func pushMessages(db *sql.DB, public, private, contact string) (job.Poll, error) {
	sender, err := webpush.New(private, contact)
	if err != nil {
		return nil, err
	}
	if sender.PublicKey() != public {
		return nil, errors.New("VAPID_PUBLIC_KEY does not match VAPID_PRIVATE_KEY")
	}
	return provider{sender, net.DefaultResolver.LookupNetIP, sender.Send}.poll(db), nil
}

type provider struct {
	sender *webpush.Sender
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	send   func(*http.Request, netip.Addr) error
}

func (p provider) poll(db *sql.DB) job.Poll {
	return domain.PushMessages(db, func(ctx context.Context, s domain.PushSubscription, payload []byte) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ip, err := s.Resolve(ctx, p.lookup)
		if err != nil {
			return err
		}
		req, err := p.sender.Request(ctx, s.Endpoint, s.P256dhKey, s.AuthKey, payload)
		if errors.Is(err, webpush.ErrSubscription) {
			return webpush.ErrExpired
		}
		if err != nil {
			return err
		}
		req.Header.Set("Urgency", "high")
		return p.send(req, ip)
	})
}
