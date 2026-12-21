// Package channels handles Campfire's Action Cable subscriptions.
package channels

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

// NewServer shares one listener across the application's connections.
func NewServer(db *sql.DB, names *signed.Verifier[int64], cookie web.SessionCookie, hub *cable.Hub) *actioncable.Server {
	stream := cable.Stream{Source: cable.SQLite{DB: sqlite.Wrap(db)}, Hub: hub}
	s := streams{db: db, names: names, cookie: cookie, listener: stream.Shared()}
	return &actioncable.Server{Connect: s.connect}
}

type streams struct {
	db       *sql.DB
	names    *signed.Verifier[int64]
	listener *cable.Listener
	cookie   web.SessionCookie
}

func (s streams) connect(r *http.Request) (actioncable.Connection, error) {
	token := s.cookie.Token(r)
	user, err := accounts.Resume(r.Context(), sqlite.Wrap(s.db), token)
	if errors.Is(err, accounts.ErrUnauthorized) {
		return actioncable.Connection{}, actioncable.ErrUnauthorized
	}
	if err != nil {
		return actioncable.Connection{}, err
	}
	c := connection{s, token, user}
	remote, err := accounts.RemoteUser(user).Subscribe(r.Context(), s.listener)
	check := c.check
	sidebar := actioncable.SubscribeTo[string](s.listener, chat.DirectoryTopic(user), check)
	imports := actioncable.SubscribeTo[string](s.listener, chat.ImportTopic, c.adminAccess)
	return actioncable.Connection{
		Remote:        remote,
		Check:         check,
		CheckInterval: time.Minute,
		Channels: map[string]actioncable.Subscribe{
			"RoomMessagesChannel":        c.roomMessagesChannel,
			"TypingNotificationsChannel": inRoom(c.typingNotificationsChannel),
			"PresenceChannel":            inRoom(c.presenceChannel),
			"SidebarChannel":             sidebar,
			"ImportsChannel":             imports,
		},
	}, err
}

type connection struct {
	streams
	token string
	user  int64
}

func (c connection) check(ctx context.Context) error {
	id, err := accounts.Resume(ctx, sqlite.Wrap(c.db), c.token)
	if errors.Is(err, accounts.ErrUnauthorized) || err == nil && id != c.user {
		return actioncable.ErrUnauthorized
	}
	return err
}

func (c connection) adminAccess(ctx context.Context) error {
	viewer, err := accounts.CurrentViewer(ctx, c.db, c.token)
	if err != nil {
		return roomError(err)
	}
	if viewer.UserID != c.user || !viewer.Administrator {
		return actioncable.ErrReject
	}
	return nil
}
