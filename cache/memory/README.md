# Private in-memory caches

Use `memory.Open(ctx)` for a disposable [cache](../README.md) in a test or
development process. Each call runs the SQLite migrations on its own database.
The store keeps a single connection open. Close `store.DB` when finished.

```go
store, err := memory.Open(ctx)
if err != nil {
    return err
}
defer store.DB.Close()
values := cache.Typed(store, cache.Text[string]{})
return values.Set(ctx, "greeting", "hello", time.Minute)
```
