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
application generated, for example with `storage.Thumbnail(data, 256, 256)`.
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

For authenticated multipart uploads, register the action on the generated
mux in `web/routes.go`. This keeps the form and upload under the same
session-bound `web.FormProtection` policy. A separate `web.Forms` wrapper
cannot verify a token bound to the session cookie.

## Direct browser uploads

The [SQLite photo editor](../examples/sqlite/direct.go) accepts Rails'
`activestorage.js` with `data-checksum-algorithm="sha256"`. It uses three
different [signed messages](../signed/README.md) for upload, attachment
and viewing. Keep the upload key independent of the browser's filename.
`ParseDirectUpload` sanitizes the optional `Filename` for display and
excludes it from the JSON upload grant. To retain it, include it in the
separate attachment grant and escape it when rendering HTML.

1. Authenticate the metadata POST, check CSRF and bound the JSON body.
   Call `upload, err := storage.ParseDirectUpload(data, 5<<20)`. Reject
   malformed JSON with 400 and `storage.ErrInvalidUpload` with 422.
   Check `upload.Media` against the application's allowlist. The limits
   here cover a nonempty single file and a canonical SHA-256 checksum.
2. Reserve a unique storage key. Sign the key and the complete
   `storage.DirectUpload` together for a short-lived PUT. Separately sign
   the key, editor identity, target record and expected version for
   attachment. Return `upload.Respond(w, signedID, putURL)` to the browser.
   A write error here can leave an unused reservation for cleanup.
3. On PUT, verify the signature, expiry and key first. Reject a request
   unless `upload.Accepts(r)` matches the method, length and single media
   type. Stage at most `upload.Size+1` bytes. Check the actual size,
   compare SHA-256 with `upload.Digest` and validate the content before
   publication. The signed metadata alone cannot prove what arrived.
   A retry must never overwrite the published original.
4. On final submit, recheck authorization, verify the attachment grant
   and confirm publication inside the write transaction. Issue a fresh
   download link for the attachment. Recheck live references before
   purging an abandoned original or any derived preview.

[Local publication and sweep](../examples/sqlite/photos.go) use a rooted
directory, hard links and SQLite's writer lock. Campfire stores the
bytes in PostgreSQL and rolls them back with the message. Neither
workflow requires a global blob table.
