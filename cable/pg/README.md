# PostgreSQL notifications

Use one dedicated PostgreSQL session to wake readers across processes.
Import `github.com/mbriggs/grail/cable/pg` as `cablepg` and
`github.com/mbriggs/grail/record/pg` as `pg`.

```go
notifications := new(cablepg.Listener)
go notifications.Listen(ctx, pool.Config().ConnConfig)
select {
case <-notifications.Ready():
case <-ctx.Done():
    return ctx.Err()
}

log := cable.Log{DB: pg.Wrap(pool)}
listener := &cable.Listener{Source: log, Hub: &notifications.Hub}
```

Use a direct or session-pooled connection. Cancel `ctx` to stop listening.
The listener retries lost connections and wakes every subscriber on reconnect.

For a refresh without a retained payload, call
`cablepg.Publish(ctx, tx, "room:42")` inside the transaction that changes
the room. PostgreSQL delivers the topic on commit. Keep private data out of
topic names. For ordered messages, [broadcast through the log](../README.md#retained-messages).
The log already sends a notification as part of each write.
