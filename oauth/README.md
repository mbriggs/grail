# OAuth

`oauth` lets other programs act for your users, within what each user allowed. It is an
OAuth 2.1 authorization server. It gives out codes and tokens, and checks them on your
API. Your application keeps the page where a user approves an app.

In an application with sign-in, run

```sh
bin/grail generate oauth
```

This writes the approval page, a page of connected apps, an API base controller, the
cleanup job, two commands and their tests. The
[generator guide](../cmd/grail/README.md#let-other-apps-in) lists the files.

## Add an API route

Declare what an app can ask for. Users read each label before they agree.

```go
var Scopes = []oauth.Scope{
    {Name: "account.read", Label: "See your email address", Default: true},
    {Name: "orders.read", Label: "See your orders"},
    {Name: "orders.write", Label: "Change your orders"},
}
```

Then name the scopes that a controller needs, and register it in `registerAPI`.

```go
type OrdersController struct{ Controller }

func (*OrdersController) Filters() web.Filters[*OrdersController] {
    return web.Filters[*OrdersController]{
        {Before: oauth.Require[*OrdersController]("orders.read")},
        {Before: oauth.Require[*OrdersController]("orders.read", "orders.write"), Only: []string{"Create"}},
    }
}

func (c *OrdersController) Index(ctx context.Context) (web.Response, error) {
    orders, err := domain.Orders.Where(domain.Orders.UserID.Eq(c.Access.UserID)).All(ctx, c.DB)
    if err != nil {
        return nil, err
    }
    return web.RenderJSON(orders, http.StatusOK), nil
}
```

`server.Protect` wraps the whole API, so a route you forget to think about still answers
401 without a token. A scope says what the app may do. It doesn't say what the user may
do, so keep checking that too. A misspelled scope in `Require` answers 500.

The path is yours to choose, such as `/mcp`. Declare one resource for each API, since a
token works for only one of them. An app that names none gets the first, so add new ones
at the end. To give out fewer scopes on some deployment, declare
fewer: tokens that already exist lose the others at once. To turn everything off, don't
mount the server.

A response with status 401 or 403 tells the app what it lacks and where to find out
more, in `WWW-Authenticate`. In a handler of your own, `oauth.Forbid(w, r, "orders.write")`
sends that 403. It returns false and sends nothing if the resource doesn't offer the scope.

## Approve an app

`Authorization` checks the app's request, and `Approve` answers it inside your
transaction. The generated controller does both. If you write your own:

- Check that the user is present, with a password or a passkey, since an approval
  outlasts their session. Then check their session again after `LockUser` in the same
  transaction. Otherwise an approval can slip past a password change.
- Show `Request.Host()`. An app picks its own name, but codes go only to an address
  that it registered.
- Skip the page only when `Client.Trusted` is set. `AddClient` trusts only a `Confidential`
  client. Without a secret, whoever takes over a session could turn it into lasting
  access, with nobody asked. It also refuses to trust an app on a user's computer, because
  any other program there could pose as it. A client without a secret that was trusted
  before goes through the page again. Its connections stay.
- Keep Turbo off the form with `data: {turbo: "false"}`. The answer goes to another
  site, which Turbo's requests can't follow.

A user who approves an app twice, as on two computers, has two connections. If a code or
refresh token is used a second time, somebody may have copied it, so that connection
ends. The other one goes on.

Networks lose replies, and two windows of an app can refresh at once, so a used refresh
token still works for a minute. If a thief used that minute, two sets of tokens work for
a while. The next refresh stops one set, and trying to refresh that one ends the
connection.

## End access

| Call | Ends |
| --- | --- |
| `server.Disconnect(ctx, user, clientID)` | One app's access to a user, at their request |
| `server.DisconnectIn(ctx, tx, user, clientID, actor)` | The same, by someone else, in your transaction |
| `oauth.DisconnectUser(ctx, tx, user)` | Every app's access to a user |
| `Settings.Active` returning false | Every app's access, for as long as it's false |

Call `DisconnectUser` in the transaction that changes a password, after that write. The
generated reset does. Use `DisconnectIn` for an admin's page, and check in the same
transaction that they still are an admin. The event names them in `ActorID`. Lock both
people's rows in the order of their IDs:

```go
app, err := record.Transaction(ctx, db, func(tx record.Tx) (oauth.Client, error) {
    if err := domain.LockForAdmin(ctx, tx, admin, user); err != nil { // Yours: locks both, and checks the admin.
        return oauth.Client{}, err
    }
    return server.DisconnectIn(ctx, tx, user, clientID, admin)
})
```

Both calls return the app, so that a page can name it, and `sql.ErrNoRows` if it had no
access. `server.Connections` lists what a user has connected, for a page of your own.

Access tokens last an hour, and an app that goes unused for 30 days has to be approved
again. Change these with `AccessLife` and `RefreshLife`. Ending a connection stops its
access tokens at once, since each request looks its token up.

## Give an app a secret

An app that runs on its own server can prove who it is:

```go
client, err := server.AddClient(ctx, oauth.NewClient{Name: "Billing", Redirects: redirects, Confidential: true})
secret, err := server.ReplaceSecret(ctx, client.ID, 0)
```

From a shell, use the generated `create-oauth-client --confidential` and
`replace-oauth-secret`. Show the secret now, because only its digest is saved. Without one the app can't sign in.
To change it without an outage, call `ReplaceSecret(ctx, client.ID, 24*time.Hour)`: the
old one works for a day beside the new one. Only one old secret is kept that way. If a
secret leaked, pass zero, and end the access it was used for too, since tokens that were
already given out stay.

The app sends its secret in a Basic header or in the form. It still has to use PKCE.

If you upgrade from a version without secrets, run the `client_secrets` migration, replace
every process that serves OAuth, and only then add apps with a secret. An older process
doesn't ask for it.

## Let programs in without a user

A nightly export acts for itself. Give such programs a resource of their own:

```go
Resources: []oauth.Resource{
    {Path: "/api", Scopes: Scopes},
    {Path: "/machine", Machines: true, Scopes: []oauth.Scope{{Name: "orders.export"}}},
},
```

```go
client, err := server.AddClient(ctx, oauth.NewClient{Name: "Nightly export", Machine: true, Scopes: []string{"orders.export"}})
```

Wrap the second API with `server.Protect("/machine", exports)`. A program's token works
only there, and a user's doesn't, so `Access.UserID` is always a real user behind `/api`.
If both need the same data, give each a route. The program sends
`grant_type=client_credentials` with its secret, gets a token for an hour, and asks again
when that ends.

## Check tokens in another service

If your API runs as a service of its own, set `Settings.Introspection` and add the service
as a client that names the resources it serves:

```go
server.AddClient(ctx, oauth.NewClient{Name: "Search", Introspects: []string{"/api"}})
```

It has a secret, and posts each token to `/oauth/introspect`. The answer names the user,
the app, the scopes and when the token ends. For anything else, such as a token of
another resource, it is only `{"active": false}`.

## Let in apps that describe themselves

Claude, Claude Code and ChatGPT each publish a small document about themselves, and use
its address as their client ID. Set `ClientDocuments: true` to let such apps in. The server
reads the name and the redirects from the document when somebody opens the approval page,
and saves the app only once a user approves it. This follows
[a draft](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-client-id-metadata-document-03)
that MCP now prefers over registration.

`Client.Site()` is the host that published the document, such as `claude.ai`. Show it on
the approval page, as the generated one does. `Client.Name` starts with it too, as in
`claude.ai: Claude Code`, so an older page can't hide it. It answers for the name and the redirects.
It doesn't prove which program is asking: any program on a user's computer can use a
document with a local redirect.

- The server fetches only public https addresses on the usual port, without following
  redirects, for at most 5 seconds and 5 KB. It keeps a document for as long as the site
  says, up to a day, or for 5 minutes if the site doesn't say.
- It makes at most 60 such requests a minute to one site, and 300 in all. Limit how often a
  user can open the approval page too, as the generated controller does.
- If a document can't be read or is wrong, nobody new can approve the app. The log says
  why. Those who are connected stay, even if the document names another client, where the
  draft would end their access. A site's mistake shouldn't disconnect all your users.
- Such an app can't be trusted and has no secret. Its ID is a web address, so send it in a
  form field and not in a path.

### Upgrade the pages

If you generated OAuth with an earlier version, change these before you set
`ClientDocuments`. New applications have them.

In the approval controller, limit `Show` as well as `Create`, with a limit such as 30 in 3
minutes for each user. When either limit is reached, answer without calling
`Authorization`, which can fetch a document. Also send the scopes that the page showed back
in the form, and pass those to `Approve`. A document can ask for more between the page and
the answer:

```go
// In the page's form: {{ f.HiddenField("scopes", value: data.Shown()) }}
func (a approval) Shown() string { return strings.Join(a.ScopeNames(), " ") }

// In Create, once the password is right:
shown, err := web.ParamText(c.Request, "scopes")
if err != nil {
    return nil, err
}
server.Approve(ctx, tx, request, oauth.Approval{UserID: c.UserID, Scopes: strings.Fields(shown)})
```

On the approval page, show `data.Client.Site()`. If `data.Local()` is true, or `data.Host()`
isn't that site, ask the user to go on only if they just started this themselves.

On the page of connected apps, send the app's ID in the form. In the controller, rename
`Index` to `Show`, also in `web.Methods`, and read the ID with `web.ParamText`:

```go
ButtonTo("Disconnect " + app.Client.Name, "/connected-apps", method: "delete", params: {client_id: app.Client.ID})
web.NewRoutes(mux).Resource("connected-apps", controllers.ConnectedApps(app, server))
```

Then run the `client_documents` migration and replace every process before you
set this. An older process refuses these apps, so going back to an older version also stops
the apps that are already connected.

## Let apps add themselves

Set `Registration: true` to let any app register, as older MCP clients do. Those
apps are marked `Client.Registered`, can't be trusted, and are forgotten if nobody
approves them for a day. A mistake in their requests shows a page instead of a
redirect, so that nobody can use your site to send visitors elsewhere.

You can use this beside `ClientDocuments`. `Event.ClientSource` says how each app came:
`added`, `registered` or `document`. Once no app that people use is `registered`, turn
`Registration` off. Those who are connected stay.

## Endpoints

| Path | Purpose |
| --- | --- |
| `GET /oauth/authorize` | Your approval page |
| `POST /oauth/token` | Trade a code, a refresh token or a program's secret (RFC 6749, with PKCE) |
| `POST /oauth/revoke` | End a token (RFC 7009) |
| `POST /oauth/introspect` | Check a token (RFC 7662), if you turn it on |
| `POST /oauth/register` | Add an app (RFC 7591), if you turn it on |
| `GET /.well-known/oauth-authorization-server` | What the server offers (RFC 8414) |
| `GET /.well-known/oauth-protected-resource/api` | What the API needs (RFC 9728) |

An address can call the token endpoint 60 times a minute, the revocation endpoint 60
times a minute, and register 20 apps an hour. It can check 3,000 tokens a minute, but
after 60 failed sign-ins it has to wait. `Settings.Limits` does the counting. The generated
counters live in one process, so pass a shared cache's counters if you run several.

Codes and tokens are saved only as SHA-256 digests. `Settings.OnEvent` hears about
approvals, refusals and endings after they commit, and never sees a token. By default
each one goes to the log.

Many of the edge cases here come from [Doorkeeper](https://github.com/doorkeeper-gem/doorkeeper),
whose changelog records what real apps got wrong.

Only PKCE with S256 is offered. There is no implicit or password grant. Apps that add
themselves never get a secret, even if they ask for one. Device codes aren't here yet, and
neither is OpenID Connect.

## Test your API

```go
token := oauthtest.Token(t, server, db, "/api", user.ID, "orders.read")
r.Header.Set("Authorization", "Bearer "+token)
```

`oauthtest.MachineToken(t, server, "/machine", "orders.export")` gives a program's token.

[The generated tests](../cmd/grail/scaffold/oauth_test.tmpl) go through the approval page
too.
