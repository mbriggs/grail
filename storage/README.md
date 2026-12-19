# Attachments

Authorize each request before opening the file. Check that the link
still refers to the same revision. For a download, pass the display
name and a seekable reader positioned at the beginning.

```go
storage.ServeDownload(w, r, photo.Name, file)
```

Use `storage.HumanSize(size)` for English file sizes and upload limits.
For example, 1152 bytes displays as `1.13 KB`. The unit changes at exact
powers of 1024. Compare the original byte counts when enforcing a limit.

Mount on GET. The caller owns the reader and must close it if necessary.
The response uses an attachment disposition, a sanitized filename and
a binary content type even for an HTML or SVG upload. Use
`storage.ServePNG(w, r, bytes.NewReader(preview))` only for PNGs the
application generated, for example with `storage.Thumbnail(data, 256, 256)`.
Check for a nil result before serving. A filename or a client-provided
media type cannot establish that a file is safe to display.

### Identifying an upload

After authorizing the upload and checking the multipart file's size,
pass the permitted header to `storage.OpenUpload`. Close the file
within the request.

```go
file, err := storage.OpenUpload(input.Attachment)
if err != nil {
    return err
}
defer file.Close()
kind, err := file.MediaType()
if err != nil {
    return err
}
return saveRecording(ctx, file, kind)
```

`MediaType` reads up to 512 bytes and leaves the file position unchanged.
For containers such as WebM, the declared type can help choose between
audio and video controls. Treat both the filename and the declared type
as untrusted. [Campfire](../examples/campfire/chat/files.go) decodes images
under a separate byte limit and serves originals as binary downloads.

For a stream such as an HTTP response, use `storage.SpoolUpload`. It
returns the same seekable upload at offset zero. Grail unlinks the temporary
file before writing data. The caller closes both the upload and the source.

```go
defer response.Body.Close()
file, err := storage.SpoolUpload(response.Body, "recording.webm", response.Header.Get("Content-Type"), 8<<20)
if err != nil {
    return err // errors.Is(err, storage.ErrUploadTooLarge) identifies the size limit
}
defer file.Close()
kind, err := file.MediaType()
if err != nil {
    return err
}
return saveRecording(ctx, file, kind)
```

For audio duration, video posters and browser playback copies, see [media](media/README.md).

### Image previews

The in-process helpers check file bytes and use only PNG, JPEG, GIF and WebP
decoders. Importing another image codec cannot enable it for uploads.
For TIFF, AVIF and HEIC, [prepare a PNG in a worker](media/README.md).
For other formats, offer the original as a download or reject the upload.

For several sizes, decode once. Each thumbnail uses the original pixels
and JPEG orientation. Keep the decoded image only while making the variants.

```go
source, err := storage.DecodeImage(upload)
if err != nil {
    return err
}
large := source.Thumbnail(512, 512)
small := source.Thumbnail(192, 192)
```

Check both results before saving. Use `source.Format` for the detected
format and `source.Fit(width, height)` for a custom encoder. Treat the
returned pixels as read-only because a fit can reuse the source image.

For smaller previews, import `github.com/mbriggs/grail/storage/webp`.
Generate the bytes once during upload and store them with the record.

```go
data, err := webp.Thumbnail(ctx, upload, 512, 512)
if err != nil {
    return err
}
if data == nil {
    return errors.New("unreadable image")
}
```

After authorization, serve the stored bytes from a GET handler.

```go
preview := storage.Preview(data)
if preview == nil {
    http.NotFound(w, r)
    return
}
preview(w, r)
```

`Preview` recognizes generated PNG and WebP headers. Only use it with
trusted output. Both thumbnail encoders apply JPEG orientation, preserve
aspect ratio and transparency, and use the first frame for animations.
WebP compresses colors with some loss. Choose PNG for exact colors.
To preserve an animation, serve the validated original separately.

The serving helpers allow a single byte range and default to private, no-store
caching. Set a different cache policy before calling them if appropriate.
They abort a committed transfer on a reader error or premature EOF.
A seek failure returns a generic error to the client. Report backend
diagnostics at the reader if needed. No helper holds a database
connection or owns authorization.

[Campfire](../examples/campfire/chat/files.go) checks membership
and file identity on every new database chunk. [SQLite inventory](../examples/sqlite/photos.go)
verifies an expiring link and a live attachment before opening a cached
variant. Removing a link cannot take back bytes already sent.

For authenticated multipart uploads, register the action on the generated
mux in `web/routes.go`. This keeps the form and upload under the same
session-bound `web.FormProtection` policy. A separate `web.Forms` wrapper
cannot verify a token bound to the session cookie.

## Local disk

Use `storage.Disk` on a private filesystem that supports hard links.
Open the directory once with `os.OpenRoot` and close it at shutdown.
Only trusted code should write there. The application chooses who can
upload and which record can refer to the returned key.

Save the helper below as `photos/store.go` and run `go mod tidy` from
the shop root to include the image dependencies. Verify with `go test ./...`.

This helper accepts an image up to 1 MiB. It publishes the original
only after a successful decode, then stores a PNG preview. Limit concurrent
decodes separately since a small JPEG can expand to millions of pixels.

```go
package photos

import (
    "bytes"
    "io"

    "github.com/mbriggs/grail/storage"
)

const MaxBytes = 1 << 20

func Store(disk storage.Disk, src io.Reader) (string, error) {
    key, err := disk.Reserve()
    if err != nil {
        return "", err
    }
    var preview []byte
    check := func(r io.Reader, size int64) error {
        data := make([]byte, size)
        if _, err := io.ReadFull(r, data); err != nil {
            return err
        }
        preview = storage.Thumbnail(data, 256, 256)
        if preview == nil {
            return storage.ErrInvalidUpload
        }
        return nil
    }
    if _, err := disk.Publish(key, "original", src, MaxBytes, check); err != nil {
        return "", err
    }
    _, err = disk.Publish(key, "small.png", bytes.NewReader(preview), int64(len(preview)), nil)
    if err != nil {
        return "", err
    }
    return key, nil
}
```

### Upload from a generated shop

For the complete controller, route and form, follow the
[private portrait walkthrough](../docs/guides/portrait.md).

Set the [multipart and concurrency limits](../docs/guides/portrait.md#limit-portrait-uploads)
on the existing form protection wrapper. Keep the file limit in
`photos.MaxBytes` so the controller and disk store enforce the same size.

Use a [multipart form](../web/README.md#files-and-secrets) with the
session's authenticity token and a file input named `portrait`. In the
authenticated action, call
`part, ok := web.SingleFile(c.Request, "portrait", photos.MaxBytes)`.
Reject `!ok` or `part == nil` for a required file. Check the error from
`part.Open()`, defer closing the file, then pass it to `photos.Store`.

After both writes succeed, save the key on the authorized record.
If you add a nullable `photo_key` column, apply the migration and run
`bin/grail db:generate` in **each** shop before using `domain.Users.PhotoKey`.
Refresh the PostgreSQL test database as in the [quickstart](../README.md#scaffold-a-web-app).
For a read, load the current key through that record, open
`disk.Root.Open(key + "/original")` and defer closing the file. Use the
download helpers above. Never accept a directory or variant path from
the request. Give changed transforms new filenames.

Each call above reserves a new key. For retries on an existing key,
bind the grant to an expected checksum and verify it in the callback.
`Publish` returns `false, nil` when a file already exists. It never
compares or replaces that file. Treat `storage.ErrInvalidUpload` as
invalid input and propagate filesystem failures.

### Cleanup

A failed transaction or interrupted upload can leave files behind.
Choose a cutoff older than all valid grants and in-flight writes. Run
`disk.Sweep(cutoff, visit, "obsolete.png")` periodically. In `visit`,
exclude concurrent attachments, check every table that can use the
key, and call `disk.Root.RemoveAll(key)` only when no reference remains.
Hold the exclusion through removal. Attachment must take the same lock
and confirm the original exists before committing. SQLite can use an
immediate writer transaction. On PostgreSQL, both operations can lock
the same reservation row before checking references.

Sweep itself removes old temporary files and explicitly retired variants
from surviving directories. A callback failure stops the pass. Retry
after correcting it. Atomic publication prevents partial reads. Durability
across power loss depends on the filesystem and its sync policy.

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
