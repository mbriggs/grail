# Process-local caching

Use `memory.New[string](maxBytes)` for immutable strings. Named string types such as `template.HTML` retain their type. Copies made with `WithVersion` share one least-recently-used list and byte budget.

```go
fragments := memory.New[string](64 << 20)
fragments.Set("card", rendered, time.Minute)
value, hit := fragments.Get("card")
```

Use `memory.NewCounters(maxBytes)` for independent fixed-window counters. Eviction can reset a live counter. For limits shared by multiple processes, use a [database cache](../README.md#counters).
