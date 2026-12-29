package oauth

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// Connected is a client that can act for a user. A user who approved it more than
// once, as on two computers, has several connections to it.
type Connected struct {
	Client Client
	// Scopes are everything that its connections allow.
	Scopes []Scope
	// Count is how many connections it has.
	Count       int
	ConnectedAt time.Time
	// UsedAt is when the client last got a token or called the application, to the minute.
	UsedAt time.Time
}

// Connections are the clients that can act for a user, with the newest first. One that
// was approved a moment ago counts, though it may not have a token yet.
func (s *Server) Connections(ctx context.Context, user int64) (list []Connected, failure error) {
	db := s.settings.DB
	rows, err := db.Query(ctx, named(db, `SELECT k.public_id,k.name,k.redirect_uris,k.scopes,k.trusted,k.registered,k.document,k.confidential,k.machine,k.introspects,k.created_at,n.resource,n.scopes,n.created_at,coalesce(n.used_at,0)
 FROM oauth.connections n JOIN oauth.clients k ON k.id=n.client_id WHERE n.user_id=$1 AND n.ended_at IS NULL
 AND (EXISTS (SELECT 1 FROM oauth.tokens t WHERE t.connection_id=n.id AND t.refreshed_at IS NULL AND t.refresh_expires_at>$2)
 OR EXISTS (SELECT 1 FROM oauth.codes c WHERE c.connection_id=n.id AND c.used_at IS NULL AND c.expires_at>$2))
 ORDER BY n.created_at DESC,n.id DESC`), user, s.now())
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	at := map[string]int{}
	for rows.Next() {
		var c Client
		var redirects, limits, introspects, resource, scopes string
		var added, connected, used int64
		if err := rows.Scan(&c.ID, &c.Name, &redirects, &limits, &c.Trusted, &c.Registered, &c.Document, &c.Confidential, &c.Machine, &introspects, &added, &resource, &scopes, &connected, &used); err != nil {
			return nil, err
		}
		c.Redirects, c.Scopes, c.CreatedAt = strings.Fields(redirects), strings.Fields(limits), time.Unix(added, 0)
		c.Introspects = strings.Fields(introspects)
		c.Trusted = c.Trusted && c.Confidential
		i, seen := at[c.ID]
		if !seen {
			i = len(list)
			at[c.ID] = i
			list = append(list, Connected{Client: c, ConnectedAt: time.Unix(connected, 0)})
		}
		list[i].Count++
		if used > 0 && time.Unix(used, 0).After(list[i].UsedAt) {
			list[i].UsedAt = time.Unix(used, 0)
		}
		for _, scope := range s.labels(resource, strings.Fields(scopes)) {
			if !slices.Contains(list[i].Scopes, scope) {
				list[i].Scopes = append(list[i].Scopes, scope)
			}
		}
	}
	return list, rows.Err()
}

// labels are the scopes of one resource, since another can use the same names.
func (s *Server) labels(address string, names []string) []Scope {
	resource, found := s.resource(address)
	if !found || resource.Machines {
		return nil
	}
	return resource.scopes(names)
}

// Disconnect ends a client's access to a user, and any approval that the client
// hasn't used yet, at the user's own request. It returns the client, so that a page can
// name it, or sql.ErrNoRows if there was no access.
func (s *Server) Disconnect(ctx context.Context, user int64, client string) (Client, error) {
	return record.Transaction(ctx, s.settings.DB, func(tx record.Tx) (Client, error) {
		return s.DisconnectIn(ctx, tx, user, client, user)
	})
}

// DisconnectIn is Disconnect in the caller's transaction, for somebody who may do this
// for the user, such as an admin. The event names them as its actor. Check that they may
// in the same transaction. If that locks their row as well as the user's, lock both in the
// order of their IDs first, or two admins can wait for each other.
func (s *Server) DisconnectIn(ctx context.Context, tx record.Tx, user int64, client string, actor int64) (Client, error) {
	if !plainID(client) {
		return Client{}, sql.ErrNoRows
	}
	// Without it there is no resource for users, so no approval can slip in.
	if s.settings.Lock != nil {
		if err := s.settings.Lock(ctx, tx, user); err != nil {
			return Client{}, err
		}
	}
	ids, err := liveConnections(ctx, tx, ` AND k.public_id=$2`, user, client)
	if err != nil {
		return Client{}, err
	}
	ended := false
	for _, id := range ids {
		c, err := lockConnection(ctx, tx, id)
		if c.ended || errors.Is(err, sql.ErrNoRows) {
			continue // The client ended it meanwhile, or Sweep took one that was never used.
		}
		if err != nil {
			return Client{}, err
		}
		ended = true
		c.actor = actor
		if err := s.end(ctx, tx, c, Revoked); err != nil {
			return Client{}, err
		}
	}
	if !ended {
		return Client{}, sql.ErrNoRows
	}
	return findClient(ctx, tx, client)
}

// liveConnections are in the order that everything locks them.
func liveConnections(ctx context.Context, tx record.Tx, where string, args ...any) (ids []int64, failure error) {
	rows, err := tx.Query(ctx, named(tx, `SELECT n.id FROM oauth.connections n JOIN oauth.clients k ON k.id=n.client_id WHERE n.user_id=$1 AND n.ended_at IS NULL`+where+` ORDER BY n.id`), args...)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DisconnectUser ends every client's access to a user, and returns how many
// connections there were. Call it in the transaction that changes a password or
// disables the user, after that write, which holds the user's row. If the transaction
// writes no such row, lock it first as Settings.Lock does, or an approval can slip past.
// The caller knows why, so it has no event of its own.
func DisconnectUser(ctx context.Context, tx record.Tx, user int64) (int64, error) {
	ids, err := liveConnections(ctx, tx, "", user)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if _, err := lockConnection(ctx, tx, id); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	return exec(ctx, tx, `UPDATE oauth.connections SET ended_at=$1,end_reason='user' WHERE user_id=$2 AND ended_at IS NULL`, time.Now().Unix(), user)
}
