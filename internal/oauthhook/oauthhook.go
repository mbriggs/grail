// Package oauthhook lets oauthtest stand in for the sites that client documents come
// from, without a setting that an application could use by mistake.
package oauthhook

import "net/http"

// Documents makes an *oauth.Server take client documents, from web alone. Package oauth
// sets it.
var Documents func(server any, web http.RoundTripper)
