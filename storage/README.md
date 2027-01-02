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

An image can have 16 million pixels, and a photo as cameras write it 50 million (8192 by
6144). That is a baseline JPEG in one scan, with color at a lower resolution than brightness.
It takes less memory for each pixel than other files: about 75 MB for 50 million, where a
progressive JPEG in CMYK takes 384 MB for 16 million. For a larger one you get
`storage.ErrImageTooLarge`, so that a form can say so. `Thumbnail` and `Fit` return nil.

Each open photo also keeps a processor busy, about half a second for 50 million pixels. Limit
how many are open at once with `Workers` on a `Variant`, or with a semaphore of your own.

`DecodeImage` refuses a JPEG with more than 100 scans. Encoders write about ten, and a
small file with thousands can keep a processor busy for minutes.

Check both results before saving. Use `source.Format` for the detected
format and `source.Fit(width, height)` for a custom encoder. Treat the
returned pixels as read-only because a fit can reuse the source image.

Generate PNG bytes once during upload and store them with the record.
See [Campfire's encoder](../examples/campfire/internal/webp/thumbnail.go) for WebP.

```go
data := storage.Thumbnail(upload, 512, 512)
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
session-bound `web.FormProtection` policy. A separate default form handler
cannot verify a token bound to the session cookie.

## Local disk

Use `storage.Disk` on a private filesystem that supports hard links.
Open the directory once with `os.OpenRoot` and close it at shutdown.
Only trusted code should write there. The application chooses who can
upload and which record can refer to the returned key.

Use `disk.Owns(key)` to check the prefix and key format. A valid key
can still be missing or belong to a different record. Check authorization
and the live record before calling `disk.Stat(ctx, key)` or
`disk.Open(ctx, key)`. Close the returned reader after the download.

```go
func download(w http.ResponseWriter, r *http.Request, store storage.Store, key, name string) error {
    file, err := store.Open(r.Context(), key)
    if err != nil {
        return err
    }
    defer file.Close()
    storage.ServeDownload(w, r, name, file)
    return nil
}
```

For already validated bytes, `disk.Put(ctx, key, data)` publishes the
original once. Use `Publish` to stream an upload with a limit and a
validation callback. Both require a key from `disk.Reserve()`.

### Upload from a generated application

The [files guide](../examples/guides/web/content/files.md) includes
the store, controller and form. Set the [memory budget](../examples/guides/web/content/files.md#limits)
before accepting multipart uploads. Pass only server-selected directory
and variant names to the disk store. Give changed transforms new filenames.

The shop reserves a new key for each upload. For retries on an existing key,
bind the grant to an expected checksum and verify it in the callback.
`Publish` returns `false, nil` when a file already exists. It never
compares or replaces that file. Treat `storage.ErrInvalidUpload` as
invalid input and propagate filesystem failures.

### Cached variants

`disk.Variant(ctx, key, variant)` reads the cached file or generates
it once the decoder budget allows. Set `variant.Limit` to a positive
byte limit for both input and output. A cache hit does not use a worker.
Competing writers may both transform the image. The first publish wins
and every caller gets the published bytes. See the [SQLite photo
preview](../examples/sqlite/photos.go) for a budget shared with uploads.

### Cleanup

A failed transaction or interrupted upload can leave files behind.
Choose a cutoff older than all valid grants and in-flight writes. Run
`disk.Sweep(cutoff, visit, "obsolete.png")` periodically. In `visit`,
exclude concurrent attachments, check every table that can use the
key, and call `disk.Remove(ctx, key)` only when no reference remains.
Hold the exclusion through removal. Attachment must take the same lock
and confirm the original exists before committing. SQLite can use an
immediate writer transaction. On PostgreSQL, both operations can lock
the same reservation row before checking references.

Sweep itself removes old temporary files and explicitly retired variants
from surviving directories. A callback failure stops the pass. Retry
after correcting it. Atomic publication prevents partial reads. Each
new file and its name are synced before `Put` or `Publish` returns. Whether that survives
a power cut then depends on the filesystem and the disk.

## Private S3-compatible storage

`storage.Disk` and `storage.Bucket` implement `storage.Store` for immutable
originals. Keep credentials in a signing `http.RoundTripper`. Use a trusted
bucket URL, choose the prefixes at startup and set a deadline on each
operation. The adapter sends requests directly through the transport.

```go
photos := storage.Bucket{
    URL: bucketURL, Transport: signer, Limit: 5 << 20,
    Prefix: "inventory/", KeyPrefix: "photo-",
}
created, err := photos.Put(ctx, key, data)
```

Reserve a fresh key such as `"photo-" + rand.Text()` in the database
before the first attempt. Reuse that reservation after a lost reply.
`Put` sends a SHA-256 checksum and `If-None-Match: *`. If another PUT won,
`created` is false. Call `photos.Verify(ctx, key, size, digest)` to check
the stored size and checksum before attaching the original. Consume the
reservation in the same transaction as the attachment.

To mirror an existing original, reserve a separate prefix for the copies
and use the same key format on both stores. For example, given an attached
key on a `storage.Disk` named `disk`, copy it to `photos` with
`photos.Copy(ctx, disk, key)`. This reads one original into memory, up to
the bucket limit. If a previous attempt succeeded but the reply was lost,
retry the same key. Grail checks the existing object's size and checksum
and returns `storage.ErrInvalidUpload` on a mismatch.

The application decides when to copy and how to handle deletions. The
[SQLite shop](../examples/sqlite/mirror.go) checks the source reservation
again after copying because cleanup can finish while the PUT is in flight.

For direct uploads, prepare the PUT with
`req, options, err := photos.UploadRequest(ctx, key, upload)`. Have the
application sign the URL, including the method, length and exact headers
in the signature. Pass `options` to `upload.Respond`. After the browser PUT,
`photos.ReadUpload(ctx, key, upload)` checks the stored checksum and reads
back the same version to verify its bytes. Validate the file format before
creating a preview. See the [gallery editor](../examples/sqlite/gallery_bucket.go).

`Open` buffers the original up to `Limit`. For [private downloads](../examples/sqlite/original.go),
`photos.ServeDownload(w, r, key, filename)` requests metadata first. It
fetches only the selected range using the object's strong ETag, then
checks the response before writing headers. Keep a separate concurrency
limit for downloads. When access can change mid-transfer, use a buffered
response and recheck the attachment before sending it.

`Keys` collects a complete listing of owned keys in memory. A malformed
page or repeated continuation token fails the operation. Recheck all
reservations and references before calling `Remove`. A delayed PUT can
finish after cleanup, so repeat the [sweep](../examples/sqlite/publication.go)
periodically. Never reissue a removed key.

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
   For a presigned PUT, include the same browser-safe headers that the
   signer used. Grail supplies `Content-Type` from the upload. The
   [gallery](../examples/sqlite/gallery_bucket.go) passes
   `storage.UploadOptions{Headers: headers, Verify: true}` as the final
   argument. Its browser code requests server verification before attaching
   the result. Pass only headers intended for the browser. A response
   failure can leave an unused reservation for cleanup.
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
bytes in SQLite and rolls them back with the message. Neither
workflow requires a global blob table.
