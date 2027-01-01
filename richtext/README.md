# Display rich text

Import `github.com/mbriggs/grail/richtext`. Bound request bytes before
parsing. For an ordinary post, pass the submitted string to `Parse`.
It filters markup and drops embedded attachment slots and their children.

```go
post, err := richtext.Parse("<strong>Hello</strong><script>hidden</script>")
if err != nil {
    return err
}
// post.HTML is <strong>Hello</strong> and post.Text is Hello.
```

Use `post.HTML` in an HTML body and `post.Text` for search. Reject an
invalid fragment on error. Never fall back to rendering the submitted HTML.

For a plain-text preview, use `richtext.Truncate(post.Text, 200, "…")`.
The limit counts Unicode code points including the marker. A longer
marker is itself clipped. Escape the result for its destination.
For byte-limited transports, also check the encoded size.

## Links

By default, links need an HTTP or HTTPS destination with a host and no
embedded credentials. Enable other destinations explicitly.

```go
links := richtext.LinkPolicy{LocalPaths: true, Mailto: true}
doc, err := links.Scan(source, verify)
```

`LocalPaths` accepts root-relative links such as `/rooms/3/@27` under
the same rules as `web.LocalPath`. The destination still checks access.
`Mailto` accepts a single bare address such as `mailto:lee@example.org`.
Headers, recipient lists and percent escapes are excluded.

Use `links.AutoLink(post.HTML)` for display to make plain HTTP, HTTPS and
www addresses clickable. Enable `Mailto` to link email addresses too.
Existing links, code and preformatted blocks stay intact. Pass only trusted, rendered fragments and
keep the original for editing and search.

Use the same policy for `Parse`, `Scan` and `ScanMany` on every
read and write. Each document retains its policy for storage, display
and editing. A later scan cannot recover a link removed on write.

## Say what may be saved

A `Policy` names what an editor's text may contain. Without any formats it allows paragraphs and
line breaks.

```go
var letters = richtext.Policy{Formats: richtext.Bold | richtext.Italic | richtext.Links}

body, removed, err := letters.Clean(source)
if err != nil {
    return err
}
if removed != 0 {
    // Such as "headings and tables".
    errs.Add("body", "can't have "+removed.String())
}
```

A format that isn't allowed loses its tags and keeps its words, so a heading becomes a paragraph, and
each item of a list and each cell of a table gets one of its own. Allowed formats inside it stay. A link
to a forbidden address is removed like a format. Scripts, styles and elements that Grail doesn't know,
such as a video, go with their contents.

`removed` tells you which formats went, so that you can show an error, or keep the shortened text and
say so. What editors add by themselves isn't in it, such as empty paragraphs, classes and styles.

Turn the same tools off in the editor, so that nobody is offered what they can't save. That alone
protects nothing, because a request can come without the editor.

`AllFormats` allows everything that `Parse` does. `Policy.Links` takes a `LinkPolicy`.

To allow attachments too, add `richtext.Attachments` and call `Scan`. `Clean` removes them all.

```go
doc, removed, err := letters.Scan(source, func(token string) (id string, ok bool, err error) {
    id, err = photos.Allowed(ctx, db, letter.ID, token)
    if errors.Is(err, sql.ErrNoRows) {
        return "", false, nil // It's removed, and removed has Attachments.
    }
    return id, err == nil, err
})
```

An error ends the scan. Return one when a lookup fails, or a database that's away looks like a
forbidden photo and the next save loses it. Everything about an attachment comes from the browser,
its content type included, so check that this person may use it here. The document works like one from
`Scan` below.

## Mentions and attachments

`Scan` handles Action Text attachment tags and Trix figures carrying a
signed `sgid`. Supply a local verifier that checks the token's purpose
and expiry and returns a stable ID. The application must separately
authorize the viewer. For example, restrict the lookup to the current
room's visible members.

Use `ScanMany` for a page of documents. It verifies each distinct token
once per call. If a document fails to parse, the whole page fails.
Use the zero-based index to report the affected record without logging
its contents. Keep `ids` and `sources` in the same order.

```go
func scanPosts(ids []int64, sources []string, verify func(string) (string, error)) ([]richtext.Document, error) {
    docs, err := richtext.ScanMany(sources, verify)
    if bad, ok := errors.AsType[*richtext.ScanError](err); ok {
        return nil, fmt.Errorf("post %d: %w", ids[bad.Index], bad.Err)
    }
    return docs, err
}
```

When a page can show a fallback for one damaged record, range over
`policy.ScanEach(sources, verify)` with a `richtext.LinkPolicy`. Each
iteration yields a document and an error. A parse failure yields an empty
document and a `*richtext.ScanError` with the source index. Check the
error before rendering. You can continue to later records or break early.
The loop verifies each distinct token once, even across a failed record.

[Campfire](../examples/campfire/chat/mentions.go) shows a file even if
its caption is unreadable. A damaged text message gets a placeholder.
Writes and reindexing still reject parse failures.

For Rails data, verify the signed Global ID with the original verifier
settings and the `attachable` purpose. Keep the full ID during lookup.
`gid://notes/Person/1` and `gid://notes/Emoji/1` refer to different
records. A valid signature can outlive the record or a reader's access.
The [Action Text comparison](attachments_rails_test.go) shows how to read
both canonical tags and Trix figures with a URL-safe SHA-256 JSON verifier.

```go
func display(source string, verify func(string) (string, error),
    visible func([]string) (map[string]string, error)) (richtext.Content, error) {
    doc, err := richtext.Scan(source, verify)
    if err != nil {
        return richtext.Content{}, err
    }
    labels, err := visible(doc.References())
    if err != nil {
        return richtext.Content{}, err
    }
    return doc.Display(labels, "unavailable")
}
```

Ignore empty IDs and expect repeated references. A failed signature
leaves an empty ID. `Display` escapes labels, substitutes the fallback
for rejected or hidden slots and omits the tokens. Repeat the visibility
check on each read. `DisplayWith` accepts trusted inline HTML from your
renderer, so escape user input there.

The renderer receives a `richtext.Inline` for each visible occurrence.
Use `InLink` to avoid nesting anchors and `InCode` to keep labels inside
`code` and `pre`. Returning empty HTML displays the escaped label.

```go
return doc.DisplayWith(labels, "unavailable", func(ref richtext.Inline) (template.HTML, error) {
    if ref.InLink || ref.InCode {
        return "", nil
    }
    return renderLink(ref.ID, ref.Label)
})
```

For writes, resolve labels under the author's permissions and call
`doc.Stored(labels, "unavailable", "mention")`. Save the returned markup
and search text only on success. Stored markup retains authorized tokens.
Scan it again before display. Use `Editor` only for authorized editors
and recheck all tokens on submission. For groups of photos with captions, use
`ParseGallery` instead.

Use `WithPlainText` when the visible label would repeat text in a
notification. For example, a link preview follows the original URL.

```go
doc = doc.WithPlainText(func(id, label string) string {
    if isPreview(id) {
        return ""
    }
    return label
})
```

Only visible attachments reach the callback. The returned document uses
this text for display and editing. HTML and the search placeholder passed
to `Stored` stay unchanged.

## Trix photo galleries

`GalleryFigure(token, caption)` builds an editor figure. Group one or
more adjacent figures inside a `div`. A gallery accepts prose, groups
inside blockquotes and up to 32 figures in all. Bound the request before
decoding it. The editor value can occupy up to `GalleryEditorLimit`
bytes and each caption up to 1024 bytes.

```go
links := richtext.LinkPolicy{LocalPaths: true}
draft, err := links.ParseGallery(source)
if err != nil {
    return richtext.Content{}, err
}
doc, err := draft.Verify(photos.Verify)
if err != nil {
    return richtext.Content{}, err
}
previews, err := visiblePhotos(ctx, db, viewer, doc.References())
if err != nil {
    return richtext.Content{}, err
}
return doc.Display(previews)
```

Here `photos` is a `*signed.Verifier[string]` dedicated to photo references.
`Verify` checks each distinct token once, in order. A rejected token or
empty ID returns `ErrGallery`. The resulting `VerifiedGallery` keeps each
placement and caption. Its `References` lists each photo ID once.

In `visiblePhotos`, fetch the photos this viewer may see in one query.
Return a `map[string]richtext.Preview` keyed by **photo ID**. Give each
entry a fresh trusted image URL, filename and media type. Both `Display`
and `Editor` omit missing photos and their captions. Use `Editor` only
for authorized editors.

When saving, check the destination revision and claim any temporary
uploads before calling `Verify`. Find grants in `draft.Tokens()` and keep
the draft returned by `ReplaceTokens`. Verify the permanent references,
check the writer's access to every photo and save in the same transaction.
`Stored` preserves positions and captions and drops preview URLs, filenames
and child markup. Check its size before writing. See the [packing note](../examples/guides/web/content/photo-gallery.md),
[SQLite gallery](../examples/sqlite/gallery.go) and [upload transaction](../examples/sqlite/gallery_upload.go).
