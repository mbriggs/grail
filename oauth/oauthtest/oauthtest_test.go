package oauthtest_test

import (
	"context"
	"slices"
	"testing"

	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/oauth"
	"github.com/mbriggs/grail/oauth/oauthtest"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestToken(t *testing.T) {
	t.Parallel()
	db := sqlite.Wrap(testdb.SQLite(t, oauth.SQLiteMigrations()))
	server, err := oauth.New(oauth.Settings{
		DB: db, Issuer: "https://shop.example", Limits: memory.NewCounters(1),
		Resources: []oauth.Resource{{Path: "/api", Scopes: []oauth.Scope{{Name: "read", Label: "Read"}, {Name: "write", Label: "Write"}}}},
		Active:    func(context.Context, record.DB, int64) (bool, error) { return true, nil },
		Lock:      func(context.Context, record.Tx, int64) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	access, err := server.Authenticate(t.Context(), "/api", oauthtest.Token(t, server, db, "/api", 7, "read"))
	if err != nil || access.UserID != 7 || !slices.Equal(access.Scopes, []string{"read"}) {
		t.Fatal(access, err)
	}
}
