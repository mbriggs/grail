// Package oauthtest gives tests access tokens.
package oauthtest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/oauth"
	"github.com/mbriggs/grail/record"
)

const redirect = "https://client.example/callback"

// Token approves a new client for a user and returns its access token for the
// resource at a path. It goes through the server as a real client would.
//
//	token := oauthtest.Token(t, server, db, "/api", user.ID, "orders.read")
//	r.Header.Set("Authorization", "Bearer "+token)
func Token(t testing.TB, server *oauth.Server, db record.DB, path string, user int64, scopes ...string) string {
	t.Helper()
	ctx := t.Context()
	client, err := server.AddClient(ctx, oauth.NewClient{Name: "Test client", Redirects: []string{redirect}, Scopes: scopes})
	if err != nil {
		t.Fatal(err)
	}
	verifier := rand.Text() + rand.Text()
	sum := sha256.Sum256([]byte(verifier))
	resource := server.ResourceURL(path)
	request, err := server.Authorization(ctx, url.Values{"client_id": {client.ID}, "redirect_uri": {redirect}, "response_type": {"code"}, "resource": {resource},
		"scope": {strings.Join(scopes, " ")}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := record.Transaction(ctx, db, func(tx record.Tx) (oauth.Answer, error) {
		return server.Approve(ctx, tx, request, oauth.Approval{UserID: user, Scopes: scopes})
	})
	if err != nil {
		t.Fatal(err)
	}
	to, err := url.Parse(string(answer))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := server.Trade(ctx, url.Values{"grant_type": {"authorization_code"}, "client_id": {client.ID}, "redirect_uri": {redirect},
		"code": {to.Query().Get("code")}, "code_verifier": {verifier}})
	if err != nil {
		t.Fatal(err)
	}
	return tokens.Access
}

// MachineToken adds a program that acts for itself and returns its access token for the
// resource for Machines at a path.
func MachineToken(t testing.TB, server *oauth.Server, path string, scopes ...string) string {
	t.Helper()
	ctx := t.Context()
	client, err := server.AddClient(ctx, oauth.NewClient{Name: "Test program", Machine: true, Scopes: scopes})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := server.ReplaceSecret(ctx, client.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := server.Trade(ctx, url.Values{"grant_type": {"client_credentials"}, "client_id": {client.ID}, "client_secret": {secret}, "resource": {server.ResourceURL(path)}})
	if err != nil {
		t.Fatal(err)
	}
	return tokens.Access
}
