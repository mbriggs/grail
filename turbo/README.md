# Live updates

Send a rendered row to every page showing a product when someone adds a review.
The page needs one line, and you write no JavaScript. Set up an app with

```sh
bin/grail generate live
bin/grail db:prepare
```

This installs Turbo if needed, the message table, `GET /cable` and
`web/streams/streams.go`, where you declare each stream.

## Send a change to open pages

Declare the stream and who may read it. The key picks its audience.

```go
type Streams struct {
	*turbo.Streams[int64]
	Reviews turbo.Stream[int64]
}

// In New
s.Reviews, err = live.Private("reviews", func(ctx context.Context, user, product int64) (bool, error) {
	return review.Readable(ctx, db, user, product)
})
```

Subscribe the page, and use one partial for both the first render and later rows.

```grail
{{ TurboStreamFrom(view.Streams.Reviews.For(data.Product.ID), refresh: "reviews") }}
{% TurboFrameTag("reviews") do %}
	<ul id="review_list">{% for r in data.Reviews %}{% render "reviews/row", r %}{% end %}</ul>
{% end %}
```

Broadcast in the transaction that saves the review. Pages see the row only if it
commits, and an error from the broadcast undoes the review.

```go
const reviewRow web.View[helper.Base, domain.Review] = "reviews/_row"

err = c.Streams.Reviews.For(product).Append(ctx, tx, c, "review_list", reviewRow, *saved)
```

`Append`, `Prepend`, `Before`, `After`, `Replace`, `Update` and `Remove` act on
the element with the target ID. Give each row an ID. Turbo then replaces a row
that arrives twice instead of repeating it.

## Decide who may read

| Stream | Who receives it |
| --- | --- |
| `Public` | Anyone who has opened a page with it, even after signing out |
| `Private` | Visitors who pass `Config.Check` and the stream's rule |

`Check` finds the signed-in user from the session and passes them to the rule.
Both run when a page subscribes and again before every delivery, including
messages already waiting. Return `false` to end one stream and keep the others,
also when the record is gone. Return an error only for a failure such as a lost
database: the page then reconnects and tries again. Signing out closes the
connection within a minute, or at the next private change.

Expect two queries per open page for each private change. The signed name in the
page grants no access by itself. The rule guards the stream alone, so the page's
own action and its buttons must check permission too.

When someone loses access, a page with `refresh:` fetches its frame again and
follows a redirect or shows the refusal. Without it, what they already have stays
on the page. Listen for `live:rejected` on the stream element to hide it.

## Buttons in shared rows

Everyone receives the same HTML, so a row cannot contain a visitor's form token or
show a button to its author alone. Templates for live rows load only with helpers
that hold no request. The data is your choice, so leave out anything that some of
the audience may not see.

Use `TurboButtonTo` for a button. Turbo sends each visitor's own token from
`CSRFMetaTags` in the layout. Outside a frame, a redirect loads through Turbo even
if the app turned Turbo Drive off. Return `web.Head(204)` from the action when the live
change already updates the page. Inside a frame, a response without that frame
replaces it with an error.

```grail
<li id="review_{{ data.ID }}">{{ data.Body }}
	{{ TurboButtonTo("Delete", data.Path(), method: "delete") }}
</li>
```

## When each reader sees something different

Send `Reload` instead of HTML when the result depends on the reader, such as a
form with their own token or a redirect once a job finishes.

```go
err = c.Streams.Imports.For(run.ID).Reload(ctx, tx, "progress")
```

```grail
{{ TurboStreamFrom(view.Streams.Imports.For(data.ID), refresh: "progress") }}
{% TurboFrameTag("progress", refresh: "morph") do %}…{% end %}
```

Each page fetches the frame through its own action, so filters and permissions
apply as usual. That costs one page request per open page, and changes close
together share one. `refresh: "morph"` keeps focus, scroll and any open
`<details>`. If the
action redirects to a page without the frame, or answers with a 4xx, the browser
goes there. That loads the destination twice, so a one-time flash can be lost.

Turbo loads links and forms inside a frame into that frame, even with Turbo Drive
off. Put `data-turbo="false"` on a wrapper inside it to keep them ordinary.

## Missed changes

A change can commit after the page renders and before it subscribes, or while a
laptop sleeps. Name a frame with `refresh:` to fetch it again on every
connection, including the first. That costs one extra page request per
connection. Changes that arrive during the fetch are applied again afterwards,
which is why rows need IDs. A row that the fetched page already has is updated
where it stands, so to move a row, send `Remove` and then add it again. Keep forms outside this frame, because a refetch
replaces what someone typed. Without `refresh:`, a missed change appears on the
next page load.

The frame loads from the page's own URL. A page shown by a rejected form skips
this, since its URL accepts only writes. Give `refresh_path:` to fetch it there too.

## Broadcast from a domain operation or a job

`turbo` renders HTML, so a domain package doesn't import it. Let the operation
take a function and call it in its transaction.

```go
func Post(ctx context.Context, db record.DB, in Input, announce func(context.Context, record.Tx, domain.Review) error) error
```

A controller passes one that uses `c.Streams`. A worker builds its own `Streams`
with `streams.New(db, nil)`, loads the row's view and passes the same function.
It needs `SECRET_KEY_BASE` as well. This
[tested worker](../cmd/grail/testdata/announce.go) sends a row in the
transaction that finishes its job.

## Limits

- One change holds at most 64 KiB, and rendering stops there. It extends the
  write transaction, so keep queries and slow helpers out of the view. After a bulk
  edit, update one summary instead of every row.
- Set `SECRET_KEY_BASE` in production, with the same value on every server.
  To change it, keep the old one in `SECRET_KEY_BASE_PREVIOUS` while pages that were
  open then may still reconnect. The generated `web/streams/streams.go` passes it to
  `turbo.Config.Previous`.
- One process keeps 1024 pages connected, and one address an eighth of those. An IPv6
  /64 network counts as one address. Set `MaxPerIP` in `turbo.Config` to `MaxConnections`
  if most people share an office's address. Pages past a limit still load, but don't update.
- Pages connected to the process that wrote see a change at once. Other servers
  find it by polling, which includes every change a worker sends.
- A key must survive JSON unchanged. A struct with unexported fields is refused
  when you use it, since two audiences could otherwise share a topic.
- Old messages stay in the table until you trim them with `cable.Log`.

For JSON events, client commands or presence, write a
[channel](../actioncable/README.md).
