// Package channels handles Campfire's Action Cable subscriptions.
package channels

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

// NewServer shares one listener across the application's connections.
func NewServer(store events.Store, names *signed.Verifier[int64], cookie web.SessionCookie) *actioncable.Server {
	stream := &cable.Listener{Source: store.Log(), Hub: store.Hub}
	s := streams{Store: store, names: names, cookie: cookie, listener: stream}
	// A team often shares its office's address, so one address gets half the places.
	return &actioncable.Server{Listener: stream, Connect: s.connect, MaxConnections: 1024, MaxPerIP: 512}
}

type streams struct {
	events.Store
	names    *signed.Verifier[int64]
	listener *cable.Listener
	cookie   web.SessionCookie
}

func (s streams) connect(r *http.Request) (actioncable.Connection, error) {
	token := s.cookie.Token(r)
	user, err := accounts.Resume(r.Context(), s.DB, token)
	if errors.Is(err, accounts.ErrUnauthorized) {
		return actioncable.Connection{}, actioncable.ErrUnauthorized
	}
	if err != nil {
		return actioncable.Connection{}, err
	}
	c := connection{s, token, user}
	remote := accounts.RemoteUser(user)
	check := c.check
	sidebar := actioncable.SubscribeTo[string](s.listener, chat.DirectoryTopic(user), check)
	return actioncable.Connection{
		Remote:        remote,
		Check:         check,
		CheckInterval: time.Minute,
		Channels: map[string]actioncable.Subscribe{
			"RoomMessagesChannel":        c.roomMessagesChannel,
			"TypingNotificationsChannel": inRoom(c.typingNotificationsChannel),
			"PresenceChannel":            inRoom(c.presenceChannel),
			"SidebarChannel":             sidebar,
			"ImportsChannel":             c.importsChannel,
		},
	}, nil
}

type connection struct {
	streams
	token string
	user  int64
}

func (c connection) check(ctx context.Context) error {
	id, err := accounts.Resume(ctx, c.DB, c.token)
	if errors.Is(err, accounts.ErrUnauthorized) || err == nil && id != c.user {
		return actioncable.ErrUnauthorized
	}
	return err
}

func (c connection) adminAccess(ctx context.Context) error {
	viewer, err := accounts.CurrentViewer(ctx, c.DB, c.token)
	if err != nil {
		return roomError(err)
	}
	if viewer.UserID != c.user || !viewer.Administrator {
		return actioncable.ErrReject
	}
	return nil
}
