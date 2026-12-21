package main

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/webpush"
)

// newProvider signs notifications with the same identity the browser
// subscribed to. The private key stays in the delivery worker.
func newProvider(public, private, contact string) (provider, error) {
	sender, err := webpush.New(private, contact)
	if err != nil {
		return provider{}, err
	}
	key, err := webpush.ParsePublicKey(public)
	if err != nil || sender.PublicKey() != key {
		return provider{}, errors.New("VAPID_PUBLIC_KEY does not match VAPID_PRIVATE_KEY")
	}
	return provider{sender: sender, providers: accounts.PushProviders(nil)}, nil
}

type provider struct {
	sender    *webpush.Sender
	providers webpush.Providers
}

func (p provider) poll(db record.DB) (job.Poll, error) {
	return chat.PushMessages(db, func(ctx context.Context, s accounts.PushSubscription, payload []byte) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		err := p.sender.Send(ctx, p.providers, webpush.Notification{
			Endpoint: s.Endpoint, P256dh: s.P256dhKey, Auth: s.AuthKey, Payload: payload, Urgency: "high",
		})
		if errors.Is(err, webpush.ErrSubscription) {
			return webpush.ErrExpired
		}
		return err
	})
}
