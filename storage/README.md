# Attachments

Authorize each request before opening the file. Check that the link
still refers to the same revision. For a download, pass the display
name and a seekable reader positioned at the beginning.

```go
storage.ServeDownload(w, r, photo.Name, file)
```

Mount on GET. The caller owns the reader and must close it if necessary.
The response uses an attachment disposition, a sanitized filename and
a binary content type even for an HTML or SVG upload. Use
`storage.ServePNG(w, r, bytes.NewReader(preview))` only for PNGs the
application generated, for example with `storage.Thumbnail(data, 256)`.
Check for a nil result before serving. A filename or a client-provided
media type cannot establish that a file is safe to display.

Both helpers allow a single byte range and default to private, no-store
caching. Set a different cache policy before calling them if appropriate.
They abort a committed transfer on a reader error or premature EOF.
A seek failure returns a generic error to the client. Report backend
diagnostics at the reader if needed. Neither helper holds a database
connection or owns authorization.

[Campfire](../examples/campfire/chat/attachment.go) checks membership
and file identity on every new database chunk. [SQLite inventory](../examples/sqlite/photos.go)
verifies an expiring link and a live attachment before opening a cached
variant. Removing a link cannot take back bytes already sent.
