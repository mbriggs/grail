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

func open(t *testing.T) (*oauth.Server, record.DB) {
	t.Helper()
	db := sqlite.Wrap(testdb.SQLite(t, oauth.SQLiteMigrations()))
	server, err := oauth.New(oauth.Settings{
		DB: db, Issuer: "https://shop.example", Limits: memory.NewCounters(1 << 10),
		Resources: []oauth.Resource{{Path: "/api", Scopes: []oauth.Scope{{Name: "read", Label: "Read"}, {Name: "write", Label: "Write"}}}},
		Active:    func(context.Context, record.DB, int64) (bool, error) { return true, nil },
		Lock:      func(context.Context, record.Tx, int64) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return server, db
}

func TestToken(t *testing.T) {
	t.Parallel()
	server, db := open(t)
	access, err := server.Authenticate(t.Context(), "/api", oauthtest.Token(t, server, db, "/api", 7, "read"))
	if err != nil || access.UserID != 7 || !slices.Equal(access.Scopes, []string{"read"}) {
		t.Fatal(access, err)
	}
}

func TestDocumentToken(t *testing.T) {
	t.Parallel()
	server, db := open(t)
	access, err := server.Authenticate(t.Context(), "/api", oauthtest.DocumentToken(t, server, db, "/api", 7, "read"))
	if err != nil || access.UserID != 7 || !slices.Equal(access.Scopes, []string{"read"}) {
		t.Fatal(access, err)
	}
	client, err := server.Disconnect(t.Context(), 7, oauthtest.DocumentID)
	if err != nil || client.Site() != "client.example" {
		t.Error(client, err)
	}
}
