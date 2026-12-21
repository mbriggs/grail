# Importing Rails cache entries

Use `rails.DecodeString` with trusted Active Support Cache string exports. Decrypt Solid Cache exports before decoding them. The size limit applies separately to the revision and the expanded payload.

```go
entry, err := rails.DecodeString(exported, labels.MaxBytes)
if err != nil {
    return err
}
inserted, err := rails.Import(ctx, labels, key, entry, nil)
```

The destination supplies the codec when the last argument is nil. Imports preserve the original absolute deadline and skip occupied keys, including active refresh leases. See the [migration guide](../README.md#importing-older-entries) for version and encoding details.
