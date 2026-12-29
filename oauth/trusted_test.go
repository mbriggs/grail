package oauth_test

import (
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/oauth"
)

// Nobody is asked about a trusted client, so it needs a secret, and one that an earlier
// version saved without a secret is asked about again.
func TestTrustedNeedsSecret(t *testing.T) {
	const back = "https://app.example/back"
	both(t, func(t *testing.T, s *site) {
		app := oauth.NewClient{Name: "Our app", Redirects: []string{back}, Trusted: true}
		if _, err := s.server.AddClient(t.Context(), app); err == nil {
			t.Fatal("trusted a client without a secret")
		}
		trusted := func(client string) (asked, listed bool) {
			t.Helper()
			s.approve(client, ada, "redirect_uri", back)
			list, err := s.server.Connections(t.Context(), ada)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range list {
				if c.Client.ID == client {
					request, err := s.server.Authorization(t.Context(), ask(client, "redirect_uri", back))
					if err != nil {
						t.Fatal(err)
					}
					return request.Client.Trusted, c.Client.Trusted
				}
			}
			t.Fatal("the client isn't connected")
			return false, false
		}
		app.Confidential = true
		added, err := s.server.AddClient(t.Context(), app)
		if err != nil {
			t.Fatal(err)
		}
		if asked, listed := trusted(added.ID); !asked || !listed {
			t.Fatal("a client with a secret lost its trust", asked, listed)
		}
		table := "grail_oauth.clients"
		if s.db.Dialect() == arel.SQLite {
			table = "grail_oauth_clients"
		}
		if _, err = s.db.Exec(t.Context(), "UPDATE "+table+" SET confidential=$1 WHERE public_id=$2", false, added.ID); err != nil {
			t.Fatal(err)
		}
		if asked, listed := trusted(added.ID); asked || listed {
			t.Fatal("still trusted without a secret", asked, listed)
		}
	})
}
