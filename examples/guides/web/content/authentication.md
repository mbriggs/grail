# Require sign-in for edits

Make the stock list public while keeping the create, edit and delete actions behind a session.

## Generate the login form and session code {#install}

Stop the [shop](/guides/shop) server. Start with a shop that has no users
or sessions. Run these commands once from the shop directory.

```bash
bin/grail generate authentication
bin/grail db:prepare
```

The generator adds sign-in and password reset handlers, updates the
Go module and installs the migrations for the reset worker. If you
already [installed the queue](/guides/restocks#install), it keeps the
existing job migrations. The second command applies the migrations.

If you chose [PostgreSQL](/guides/migrations#postgresql), update the separate test database as well. SQLite tests prepare a temporary database each time, so skip this command for SQLite.

```bash
DATABASE_URL="${GRAIL_APP_TEST_URL:?Set the test database URL}" bin/grail db:prepare
```

Run the new session tests alongside the product tests.

```bash
go test ./...
```

The tests create their own users. Your development database still
needs a seller. You can sign in before you [configure password resets](/guides/password-reset).

## Create your first seller {#seller}

Run the generated command in the shop directory. At the hidden prompt, enter a password you use only for this local account. Use at least 12 characters and at most 72 bytes. A character such as `é` takes more than one byte in UTF-8.

```bash
go run ./cmd/create-user seller@example.org
```

The command opens the same database as the server. In `domain/authentication.go`, `CreateUser` trims and lowercases the address, checks its syntax and stores a bcrypt digest. Running the command again with the same address fails. It cannot change an existing password.

## Check the default {#default}

Start `bin/grail server` again. Visit `/products` in a private window. The browser should take you to the sign-in page. Two filters in `web/controllers/application_controller.go` run before the product action. `session` calls `loadSession`, which sets the current user ID for a signed-in visitor. `sign_in` calls `requireSignIn`, which redirects everyone else.

A plain handler mounted directly on the router never passes through this controller. Give it its own access policy.

## Publish the catalog {#public-reads}

For this shop, assume anyone may read product names and stock levels. Add this method to `web/controllers/products/products_controller.go`. The file already imports the web package.

```go
func (*ProductsController) Filters() web.Filters[*ProductsController] {
	return web.Filters[*ProductsController]{
		{Skip: "sign_in", Only: []string{"Index", "Show"}},
	}
}
```

Save the controller. Open `/products` and select the mug. The first request waits for the new build. Both pages load. Choose **Edit product** and the browser should still ask you to sign in. New actions require sign-in unless you add another exception.

The `session` filter still runs on public actions. `c.UserID` identifies a signed-in visitor and is zero for a guest, so check it before showing anything private.

Anyone can read the catalog now. The page still goes through form protection and may set a cookie. Before sharing a response through a cache, [check what the page contains](/guides/cards#sharing).

## Edit and sign out {#sign-out}

Before signing in, look at the address bar. The `return_to` parameter holds the path to the mug’s edit form. The sign-in form carries that path in a hidden field. After a successful sign-in, `c.ReturnTo("/session")` sends the seller back to the form. A seller who opens `/session/new` directly lands on `/session` instead.

Sign in with `seller@example.org` and the password you chose. On the edit form, change the count to **8** and save. Open `/session`, check the address and choose **Sign out**.

Now open the mug again. You should still see **8**. Choose **Edit product** and you should see the sign-in form. The same product has two access rules, one for reading and one for editing.

## Decide who can write {#authorization}

The generated shop lets every signed-in user edit every product. If sellers should edit only their own products, scope each lookup and write to the current seller. Hiding an edit link alone leaves the route accessible.

Registration belongs to the application. Decide who may invite more sellers before sharing this shop. The generated session pages do not provide a registration form.

## Let another app act for a seller {#other-apps}

A seller may want a calendar or an assistant to read the shop for them. Don’t give it their password. Run `bin/grail generate oauth`, then `bin/grail db:prepare`. The app sends the seller to `/oauth/authorize`, where they confirm their password and choose what to allow. The app then gets an access token that lasts an hour, and a refresh token for getting the next one.

The page stays off until you set `OAUTH_ISSUER` to the shop’s own address, such as `http://127.0.0.1:3000`. Add an app with `go run ./cmd/create-oauth-client`, followed by its name and the address that sellers return to.

Pages never accept these tokens, and the API under `/api/` accepts nothing else. A session cookie alone can’t call the API. `web/controllers/api/account_controller.go` shows an action that requires a scope. In `web/oauth_test.go`, `oauthtest.Token` gets a token for a test as a real app would.

Run `cmd/worker` with the server so that expired tokens are deleted. The [oauth package](https://pkg.go.dev/github.com/mbriggs/grail/oauth) covers scopes, disconnecting an app and what happens when a token is stolen.

## Let an agent help a seller {#agents}

A seller can also ask an AI agent to work in the shop. After `generate oauth`, run `bin/grail generate mcp`, then `bin/grail db:prepare`. Agents connect to `/mcp`, and the seller approves them on the same page as any other app. Claude and ChatGPT describe themselves on their own sites, so set `ClientDocuments` to true in `web/controllers/oauth_controller.go` to let them in. Set `Registration` too for agents that can only add themselves.

`web/agents/account.go` shows a record that an agent can read. Its `Load` finds only the seller’s own, because a scope says what kind of record an agent may read and not whose. Changes are declared too, and each says what happens if the agent sends it twice.

The [mcp package](https://pkg.go.dev/github.com/mbriggs/grail/mcp) covers changes, previews and tests.
