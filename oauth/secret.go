package oauth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
)

// credentials are how a client says who it is, in the form or in a Basic header.
type credentials struct {
	id, secret string
	basic      bool
	// tried means that it sent any proof, even an empty one.
	tried bool
}

func formCredentials(form url.Values) credentials {
	return credentials{id: form.Get("client_id"), secret: form.Get("client_secret"),
		tried: form.Has("client_secret") || form.Has("client_assertion") || form.Has("client_assertion_type")}
}

// readCredentials takes one way of signing in. A header that can't be read never falls
// back to the form.
func readCredentials(r *http.Request) (credentials, error) {
	sent := formCredentials(r.PostForm)
	headers := r.Header.Values("Authorization")
	if len(headers) > 1 {
		return sent, &Error{"invalid_request", "Send one Authorization header."}
	}
	if len(headers) == 0 {
		return sent, nil
	}
	// Some libraries send the access token that they are revoking.
	if scheme, _, _ := strings.Cut(headers[0], " "); strings.EqualFold(scheme, "Bearer") {
		return sent, nil
	}
	id, secret, ok := r.BasicAuth()
	id, idErr := url.QueryUnescape(id)
	secret, secretErr := url.QueryUnescape(secret)
	header := credentials{id: id, secret: secret, basic: true, tried: true}
	switch {
	case !ok || idErr != nil || secretErr != nil:
		return header, errClient
	case sent.secret != "":
		return header, &Error{"invalid_request", "Send the secret in the header or in the form, not in both."}
	case sent.id != "" && sent.id != id:
		return header, &Error{"invalid_request", "The header and the form name different clients."}
	}
	return header, nil
}

var errClient = &Error{"invalid_client", "The client is unknown, or its secret is wrong."}

// signIn finds the client that a request comes from. A client with a secret has to send
// it. One without can send an empty secret, as some libraries do.
func (s *Server) signIn(ctx context.Context, given credentials) (Client, error) {
	if given.id == "" && !given.basic {
		return Client{}, &Error{"invalid_request", "Send client_id."}
	}
	client, err := findClient(ctx, s.settings.DB, given.id)
	if errors.Is(err, sql.ErrNoRows) {
		return Client{}, errClient
	}
	if err != nil {
		return Client{}, err
	}
	// Its document says that it has no proof to send.
	if client.Document && given.tried {
		return Client{}, errClient
	}
	if !client.Confidential {
		if given.secret != "" {
			return Client{}, errClient
		}
		return client, nil
	}
	var known bool
	err = row(ctx, s.settings.DB, `SELECT EXISTS (SELECT 1 FROM oauth.client_secrets WHERE client_id=$1 AND digest=$2 AND (expires_at IS NULL OR expires_at>$3))`,
		[]any{client.key, digest(given.secret), s.now()}, &known)
	if err == nil && !known {
		err = errClient
	}
	return client, err
}

// ReplaceSecret gives a client with a secret a new one. Only its digest is saved, so show
// it now. The one before it works for as long as keep says, and any older ones stop. With
// zero, all of them stop at once.
//
// Tokens that the client has already stay. If a secret leaked, tokens for a user can be
// ended with Disconnect. A Machine client's last for at most Settings.AccessLife.
func (s *Server) ReplaceSecret(ctx context.Context, client string, keep time.Duration) (string, error) {
	if keep < 0 || keep > 0 && keep < time.Second {
		return "", errors.New("oauth: keep the old secret for at least a second, or pass 0 to end it now")
	}
	made := secret()
	err := s.settings.DB.Transaction(ctx, func(tx record.Tx) error {
		c, err := findClient(ctx, tx, client)
		if err != nil {
			return err
		}
		if !c.Confidential {
			return errors.New("oauth: only a Confidential client has a secret")
		}
		// Two at once would each leave a current secret.
		if err = row(ctx, tx, locking(tx, `SELECT k.id FROM oauth.clients k WHERE k.id=$1`, "k"), []any{c.key}, &c.key); err != nil {
			return err
		}
		now := s.now()
		// Never give one that is ending longer than it had.
		if _, err = exec(ctx, tx, `UPDATE oauth.client_secrets SET expires_at=$1 WHERE client_id=$2 AND (expires_at IS NULL OR expires_at>$1)`, now+seconds(keep), c.key); err != nil {
			return err
		}
		if _, err = exec(ctx, tx, `DELETE FROM oauth.client_secrets WHERE client_id=$1 AND (expires_at<=$2 OR id<(SELECT max(id) FROM oauth.client_secrets WHERE client_id=$1))`, c.key, now); err != nil {
			return err
		}
		if _, err = exec(ctx, tx, `INSERT INTO oauth.client_secrets(client_id,digest,created_at) VALUES ($1,$2,$3)`, c.key, digest(made), now); err != nil {
			return err
		}
		return s.announce(ctx, tx, Event{Kind: SecretReplaced, ClientID: c.ID, ClientName: c.Name, ClientSource: c.Source()})
	})
	if err != nil {
		return "", err
	}
	return made, nil
}
