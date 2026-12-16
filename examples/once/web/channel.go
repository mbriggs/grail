package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/signed"
)

type roomStreams struct {
	db       *sql.DB
	names    *signed.Verifier[int64]
	listener *cable.Listener
}

func (s roomStreams) connect(r *http.Request) (actioncable.Connection, error) {
	token := sessionToken(r)
	user, err := domain.Resume(r.Context(), s.db, token)
	if errors.Is(err, domain.ErrUnauthorized) {
		return actioncable.Connection{}, actioncable.ErrUnauthorized
	}
	if err != nil {
		return actioncable.Connection{}, err
	}
	check := func(ctx context.Context) error {
		id, err := domain.Resume(ctx, s.db, token)
		if errors.Is(err, domain.ErrUnauthorized) || err == nil && id != user {
			return actioncable.ErrUnauthorized
		}
		return err
	}
	subscribe := func(ctx context.Context, raw json.RawMessage) (actioncable.Channel, error) {
		var params struct {
			Name string `json:"signed_stream_name"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return actioncable.Channel{}, actioncable.ErrReject
		}
		room, err := s.names.Verify(params.Name)
		if err != nil {
			return actioncable.Channel{}, actioncable.ErrReject
		}
		authorize := func(ctx context.Context) error {
			if err := check(ctx); err != nil {
				return err
			}
			ok, err := domain.Memberships.Where(domain.Memberships.RoomID.Eq(room), domain.Memberships.UserID.Eq(user)).Exists(ctx, s.db)
			if err == nil && !ok {
				return actioncable.ErrReject
			}
			return err
		}
		if err := authorize(ctx); err != nil {
			return actioncable.Channel{}, err
		}
		sub, err := s.listener.Subscribe(ctx, domain.Topic(room))
		if err != nil {
			return actioncable.Channel{}, err
		}
		return actioncable.Channel{Close: sub.Close, Stream: func(ctx context.Context, send actioncable.Transmit) error {
			for {
				msg, err := sub.Next(ctx)
				if err != nil {
					return err
				}
				if err := authorize(ctx); err != nil {
					return err
				}
				if err := send(ctx, string(msg.Payload)); err != nil {
					return err
				}
			}
		}}, nil
	}
	return actioncable.Connection{Check: check, Channels: map[string]actioncable.Subscribe{"RoomMessagesChannel": subscribe}}, nil
}
