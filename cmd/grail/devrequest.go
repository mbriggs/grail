package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/deverror"
)

const (
	maxFormCopy  = 64 << 10
	maxValue     = 2 << 10
	maxFields    = 200
	filteredText = "[FILTERED]"
)

type field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	From  string `json:"from,omitempty"`
	Media string `json:"type,omitempty"` // The type of an uploaded file.
	// These tell a replaced or shortened value from one the browser sent.
	Redacted  bool `json:"redacted,omitzero"`
	Truncated bool `json:"truncated,omitzero"`
}

// requestInfo is what the error page shows about a request.
type requestInfo struct {
	Method     string  `json:"method"`
	Path       string  `json:"path"`
	Note       string  `json:"note,omitempty"`
	Curl       string  `json:"curl,omitempty"`
	Parameters []field `json:"parameters,omitempty"`
	Headers    []field `json:"headers,omitempty"`
	Cookies    []field `json:"cookies,omitempty"`
	Answer     []field `json:"-"` // The report has these under its response.
	Status     int     `json:"-"`
}

type requestKey struct{}

// seenRequest keeps what the browser sent, before the proxy changes it.
type seenRequest struct {
	header http.Header
	body   *bodyCopy
	url    url.URL
	method string
	host   string
	length int64
}

// remember copies a request's details and the start of any form it sends.
func remember(in, out *http.Request) *http.Request {
	seen := &seenRequest{header: in.Header.Clone(), url: *in.URL, method: in.Method, host: in.Host, length: in.ContentLength}
	seen.header.Set("Host", in.Host)
	if isForm(in.Header) && out.Body != nil && out.ContentLength != 0 {
		seen.body = &bodyCopy{ReadCloser: out.Body, left: out.ContentLength}
		out.Body = seen.body
	}
	return out.WithContext(context.WithValue(out.Context(), requestKey{}, seen))
}

func isForm(h http.Header) bool {
	media, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	return media == "application/x-www-form-urlencoded" || media == "multipart/form-data"
}

// bodyCopy keeps the start of a body as it passes. The app can answer while
// the transport is still reading. It can also answer after the last byte of a
// declared length but before the transport reads the end of the body.
type bodyCopy struct {
	io.ReadCloser
	start bytes.Buffer
	left  int64 // Bytes still to come, or negative when no length was declared.
	mu    sync.Mutex
	cut   bool
	ended bool
}

func (b *bodyCopy) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	room := maxFormCopy - b.start.Len()
	b.start.Write(p[:min(n, room)])
	b.cut = b.cut || n > room
	if b.left > 0 {
		b.left -= int64(n)
	}
	b.ended = b.ended || b.left == 0 || errors.Is(err, io.EOF)
	return n, err
}

func (b *bodyCopy) copied() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.start.Bytes()), b.ended && !b.cut
}

func describeRequest(resp *http.Response, route string, missed ...deverror.Detail) *requestInfo {
	seen, ok := resp.Request.Context().Value(requestKey{}).(*seenRequest)
	if !ok {
		return nil
	}
	hidden := make(map[string]bool)
	for _, d := range missed {
		maps.Copy(hidden, hiddenValues(d, seen.url.EscapedPath()))
		// The page that sent a form can have private values of its own.
		if from, err := url.Parse(seen.header.Get("Referer")); err == nil {
			maps.Copy(hidden, hiddenValues(d, from.EscapedPath()))
		}
	}
	parameters := pathFields(route, seen.url.EscapedPath(), hidden)
	whole := true // Whether Parameters hold the entire body.
	info := &requestInfo{Method: seen.method, Path: filterURL(seen.url.EscapedPath(), hidden), Status: resp.StatusCode}
	query, err := url.ParseQuery(seen.url.RawQuery)
	if err != nil {
		info.Note = "Part of the query could not be read, so it is not shown."
		whole = false
	}
	info.Parameters = slices.Concat(parameters, valueFields(query, "query"))
	if seen.body != nil {
		data, complete := seen.body.copied()
		form, read := formFields(seen.header.Get("Content-Type"), data)
		info.Parameters = append(info.Parameters, form...)
		if !complete || !read {
			whole = false
			info.Note = "The form was too long or stopped early, so some fields may be missing."
		}
	} else if !isForm(seen.header) && (seen.length != 0 || seen.header.Get("Content-Type") != "") {
		whole = false
		info.Note = "The request body is not a form, so it is not shown."
	}
	for _, c := range (&http.Request{Header: seen.header}).Cookies() {
		info.Cookies = append(info.Cookies, field{Name: c.Name, Value: filteredText, Redacted: true})
	}
	seen.header.Del("Cookie")
	info.Headers = headerFields(seen.header, hidden)
	info.Answer = headerFields(resp.Header, hidden)
	if len(info.Parameters) > maxFields {
		info.Parameters, info.Note = info.Parameters[:maxFields], "There are too many parameters to show them all."
		whole = false
	}
	media, _, _ := mime.ParseMediaType(seen.header.Get("Content-Type"))
	target := filterURL("http://"+seen.host+seen.url.RequestURI(), hidden)
	info.Curl = info.curl(target, media, whole)
	return info
}

// pathFields matches a route such as "GET /products/{id}" with its path. It
// adds the private values to hidden, since other URLs may repeat them, and
// hides any that are already there.
func pathFields(route, escaped string, hidden map[string]bool) []field {
	_, pattern, _ := strings.Cut(route, "/")
	names, values := strings.Split(pattern, "/"), strings.Split(strings.TrimPrefix(escaped, "/"), "/")
	var out []field
	for i, name := range names {
		if i >= len(values) || !strings.HasPrefix(name, "{") || name == "{$}" {
			continue
		}
		name = strings.Trim(name, "{}")
		value := values[i]
		if rest, ok := strings.CutSuffix(name, "..."); ok {
			name, value = rest, strings.Join(values[i:], "/")
		}
		if plain, err := url.PathUnescape(value); err == nil {
			value = plain
		}
		if private(name) {
			// Links repeat a wildcard's value one segment at a time.
			for part := range strings.SplitSeq(value, "/") {
				hidden[part] = part != ""
			}
			hidden[value] = value != ""
		}
		f := shown(name, value, "path")
		if hidden[value] || slices.ContainsFunc(strings.Split(value, "/"), func(part string) bool { return hidden[part] }) {
			f.Value, f.Redacted, f.Truncated = filteredText, true, false
		}
		out = append(out, f)
	}
	return out
}

func valueFields(values url.Values, from string) []field {
	var out []field
	for _, name := range slices.Sorted(maps.Keys(values)) {
		for _, value := range values[name] {
			out = append(out, shown(name, value, from))
		}
	}
	return out
}

// formFields reads what it can from the start of a form. It reports whether
// the form was well formed to its end.
func formFields(contentType string, data []byte) ([]field, bool) {
	media, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, false
	}
	if media != "multipart/form-data" {
		values, parseErr := url.ParseQuery(string(data))
		return valueFields(values, "form"), parseErr == nil
	}
	var out []field
	parts := multipart.NewReader(bytes.NewReader(data), params["boundary"])
	for {
		part, err := parts.NextPart()
		if err != nil {
			return out, errors.Is(err, io.EOF)
		}
		if part.FormName() == "" {
			continue // Go's form parser skips these too.
		}
		if name := part.FileName(); name != "" {
			f := shown(part.FormName(), name, "file")
			f.Media, _, _ = mime.ParseMediaType(part.Header.Get("Content-Type"))
			out = append(out, f)
			continue
		}
		value, err := io.ReadAll(io.LimitReader(part, maxValue+1))
		out = append(out, shown(part.FormName(), string(value), "form"))
		if err != nil {
			return out, false
		}
	}
}

func headerFields(h http.Header, hidden map[string]bool) []field {
	var out []field
	for _, name := range slices.Sorted(maps.Keys(h)) {
		for _, value := range h[name] {
			redacted := false
			if name == "Referer" || name == "Location" || name == "Content-Location" {
				filtered := filterURL(value, hidden)
				redacted = hidesValue(filtered) && !hidesValue(value)
				value = filtered
			}
			f := shown(name, value, "")
			f.Redacted = f.Redacted || redacted
			out = append(out, f)
		}
	}
	return out
}

// hidesValue reports whether text holds the marker, escaped or not.
func hidesValue(text string) bool {
	return strings.Contains(text, filteredText) || strings.Contains(text, url.QueryEscape(filteredText))
}

// filterURL hides private query values, known private path values and any
// path segment that looks like a random token. A fragment can hold
// credentials without naming them, so drop it.
func filterURL(raw string, hidden map[string]bool) string {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" {
		return filteredText
	}
	var out strings.Builder
	if u.Scheme != "" {
		out.WriteString(u.Scheme + ":")
	}
	if u.Host != "" {
		out.WriteString("//" + u.Host)
	}
	for i, segment := range strings.Split(u.EscapedPath(), "/") {
		if i > 0 {
			out.WriteString("/")
		}
		if plain, unescapeErr := url.PathUnescape(segment); unescapeErr != nil || hidden[plain] || randomLooking(plain) {
			segment = filteredText
		}
		out.WriteString(segment)
	}
	query := u.Query()
	for name := range query {
		if private(name) {
			query[name] = []string{filteredText}
		}
	}
	if len(query) != 0 {
		out.WriteString("?" + query.Encode())
	}
	return out.String()
}

func randomLooking(segment string) bool {
	return len(segment) >= 10 && strings.ContainsAny(segment, "0123456789") && strings.ContainsFunc(segment, unicode.IsLetter)
}

// private combines the names Rails and Grail's own logs filter by default.
func private(name string) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc([]string{
		"passw", "email", "secret", "token", "_key", "-key", "apikey", "crypt", "salt", "certificate", "otp", "ssn", "cvv", "cvc",
		"authorization", "cookie", "database_url",
	}, func(part string) bool { return strings.Contains(name, part) })
}

func shown(name, value, from string) field {
	redacted, truncated := private(name), false
	if redacted {
		value = filteredText
	}
	if len(value) > maxValue {
		end := maxValue
		for end > 0 && !utf8.RuneStart(value[end]) {
			end--
		}
		value, truncated = value[:end]+truncatedText, true
	}
	return field{Name: strings.ToValidUTF8(name, "\uFFFD"), Value: strings.ToValidUTF8(value, "\uFFFD"), From: from, Redacted: redacted, Truncated: truncated}
}
