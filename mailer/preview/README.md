# Mail previews

Use [a Catalog](../README.md#browser-previews) to reload a synthetic mail
example from disk on every refresh. `Catalog.Serve` starts a loopback
server, prints its URL and blocks until stopped. Use `Catalog.Handler` to
mount the same examples on a development route. Nothing is sent or captured.

Use `Serve` or `Index` for a fixed collection or `New` for one static
message. Select a body with `?part=text/plain` or `?part=text/html`.
HTML is preferred. For a complete message, `?part=headers` shows the
encoded headers as plain text. Bcc recipients and attachment downloads
stay private. Keep incoming mail out of previews.
