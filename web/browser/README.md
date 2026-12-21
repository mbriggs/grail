# Browser compatibility

Use `browser.Versions` to check the minimum versions a page supports.
An empty version leaves that browser unrestricted. Missing and unknown
user agents pass the check.

```go
supported := browser.Versions{Safari: "17.2", Chrome: "120", Firefox: "121"}
if !supported.Allows(r.UserAgent()) {
    http.Error(w, "Please update your browser", http.StatusNotAcceptable)
    return
}
```

Use `browser.Parse(r.UserAgent())` for a display name, version and system.
Clients choose their own user agent. Never use it to grant access.
