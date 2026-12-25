# Test an API that needs a token

`oauthtest.Token` approves a new client for a user and returns an access token. It takes
the same steps as a real client, so it fails if your settings would.

```go
token := oauthtest.Token(t, server, db, "/api", user.ID, "orders.read")
r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/orders", nil)
r.Header.Set("Authorization", "Bearer "+token)
client.Do(r, 200)
```

`server` can be a second one with the same settings, since tokens live in the database.
[The OAuth guide](../README.md) covers the rest.
