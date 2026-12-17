package domain

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/webpush"
)

// PushMessages signs notifications with the same identity the browser
// subscribed to. The private key stays in the delivery worker.
func PushMessages(db *sql.DB, public, private, contact string) (job.Poll, error) {
	sender, err := webpush.New(private, contact)
	if err != nil {
		return nil, err
	}
	if sender.PublicKey() != public {
		return nil, errors.New("VAPID_PUBLIC_KEY does not match VAPID_PRIVATE_KEY")
	}
	return pushDelivery(func(ctx context.Context, s PushSubscription, payload []byte) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ip, err := s.resolve(ctx, net.DefaultResolver.LookupNetIP)
		if err != nil {
			return err
		}
		req, err := sender.Request(ctx, s.Endpoint, s.P256dhKey, s.AuthKey, payload)
		if errors.Is(err, webpush.ErrSubscription) {
			return webpush.ErrExpired
		}
		if err != nil {
			return err
		}
		req.Header.Set("Urgency", "high")
		return sender.Send(req, ip)
	}).poll(db), nil
}
