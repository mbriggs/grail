# Mail previews

Pass trusted synthetic messages to `preview.Serve` to run a loopback
development server. It prints its URL and blocks until stopped. Nothing
is sent or captured.

Use `Index` for a named collection or `New` for a single read-only
handler on a development route. HTML is preferred when available.
Select a body with `?part=text/plain` or `?part=text/html`. The handler
omits headers and attachment downloads. Keep incoming mail out of previews.
