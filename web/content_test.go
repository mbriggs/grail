package web_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

type validators struct {
	LastModified time.Time
	Version      []byte
	Public       bool
}

func (v validators) Render(r *http.Request, media string, render func(io.Writer) error) web.Response {
	c := web.Controller{Request: r}
	respond := c.Revalidate
	if v.Public {
		respond = c.RevalidatePublic
	}
	return respond(media, v.Version, v.LastModified, render)
}

func TestPrivateValidator(t *testing.T) {
	serve := func(method, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, "/timeline", nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		web.ServePrivate(w, r, "text/plain", []byte("body"))
		return w
	}
	first := serve("GET", "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || first.Header().Get("Cache-Control") != "private, no-cache" || first.Body.String() != "body" {
		t.Fatal(first)
	}
	for _, candidate := range []string{tag, "W/" + tag, `"other", ` + tag, "*"} {
		w := serve("GET", candidate)
		if w.Code != 304 || w.Body.Len() > 0 || w.Header().Get("ETag") != tag {
			t.Fatal(candidate, w)
		}
	}
	if w := serve("HEAD", `"other"`); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
}

func TestPrivateRendering(t *testing.T) {
	version := []byte("timeline/version")
	serve := func(method string, h http.Header, status, calls int, body string) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, "/", nil)
		r.Header = h
		w := httptest.NewRecorder()
		w.Header().Set("Cache-Control", "no-store")
		rendered := 0
		err := web.Send(r.Context(), w, validators{Version: version}.Render(r, "text/plain", func(out io.Writer) error {
			rendered++
			_, err := io.WriteString(out, "body")
			return err
		}))
		if err != nil || rendered != calls || w.Code != status || w.Body.String() != body {
			t.Fatalf("%s %v: %v status=%d renders=%d body=%q", method, h, err, w.Code, rendered, w.Body.String())
		}
		if status == 304 && (w.Header().Get("Content-Type") != "" || w.Header().Get("Cache-Control") != "private, no-cache") {
			t.Fatal(w.Header())
		}
		return w.Header().Get("ETag")
	}
	tag := serve("GET", nil, 200, 1, "body")
	if tag == "" {
		t.Fatal("missing validator")
	}
	for _, candidate := range []string{tag, "W/" + tag, `"other,tag", ` + tag, "*"} {
		for _, method := range []string{"GET", "HEAD"} {
			if got := serve(method, http.Header{"If-None-Match": {candidate}}, 304, 0, ""); got != tag {
				t.Fatal(got)
			}
		}
	}
	serve("GET", http.Header{"If-Match": {`"other"`}, "If-None-Match": {tag}}, 412, 0, "")
	serve("GET", http.Header{"If-None-Match": {tag}, "Range": {"bytes=0-1"}}, 304, 0, "")
	serve("GET", http.Header{"Range": {"bytes=0-1"}, "If-Range": {tag}}, 206, 1, "bo")
	serve("HEAD", http.Header{"If-None-Match": {`"other"`}}, 200, 1, "")
	version = []byte("timeline/changed")
	if got := serve("GET", http.Header{"If-None-Match": {tag}}, 200, 1, "body"); got == tag {
		t.Fatal("stale validator")
	}
}

func TestPrivateFailure(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	fault := errors.New("template failed")
	broken := func(out io.Writer) error {
		if _, writeErr := io.WriteString(out, "partial"); writeErr != nil {
			return writeErr
		}
		return fault
	}
	for i, response := range []web.Response{
		validators{Version: []byte("rev")}.Render(r, "text/plain", broken),
		validators{Version: nil}.Render(r, "text/plain", broken),
		validators{Version: []byte("rev")}.Render(r, "text/plain", nil),
		validators{Public: true, Version: []byte("v1")}.Render(r, "text/plain", broken),
	} {
		w := httptest.NewRecorder()
		w.Header().Set("Cache-Control", "no-store")
		err := web.Send(r.Context(), w, response)
		if err == nil || i == 0 && !errtree.Exact(err, fault) || w.Body.Len() != 0 || len(w.Header()) != 1 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(err, w)
		}
	}
}

// Let each implementation issue its own opaque tag for the same requests.
func TestRailsPrivateRendering(t *testing.T) {
	type request struct {
		Method, Version, Tag, Modified, Since string
		Public                                bool
	}
	type result struct {
		Modified      string
		Status, Calls int
		Public        bool
	}
	const now = "Mon, 02 Jan 2006 15:04:05 GMT"
	const old = "Mon, 02 Jan 2006 15:04:04 GMT"
	var cases []request
	for _, method := range []string{"GET", "HEAD"} {
		for _, public := range []bool{false, true} {
			for _, tag := range []string{"", "TAG", `"other", TAG`, "*", `"other"`} {
				cases = append(cases, request{method, "a", tag, "", "", public})
				for _, since := range []string{"", now, old, "broken"} {
					cases = append(cases, request{method, "a", tag, now, since, public})
				}
			}
			cases = append(cases, request{method, "b", "TAG", "", "", public}, request{method, "", "", now, now, public}, request{method, "", "", now, old, public})
		}
	}
	var got []result
	tags := map[bool]string{}
	for _, tc := range cases {
		tag := tags[tc.Public]
		r := httptest.NewRequestWithContext(t.Context(), tc.Method, "/", nil)
		if tc.Tag != "" {
			r.Header.Set("If-None-Match", strings.ReplaceAll(tc.Tag, "TAG", tag))
		}
		if tc.Since != "" {
			r.Header.Set("If-Modified-Since", tc.Since)
		}
		w := httptest.NewRecorder()
		c := validators{Version: []byte(tc.Version), Public: tc.Public}
		if tc.Modified != "" {
			c.LastModified, _ = http.ParseTime(tc.Modified)
		}
		calls := 0
		err := web.Send(r.Context(), w, c.Render(r, "text/plain", func(out io.Writer) error {
			calls++
			_, err := io.WriteString(out, "timeline")
			return err
		}))
		if err != nil {
			t.Fatal(err)
		}
		if tag == "" {
			tags[tc.Public] = w.Header().Get("ETag")
		}
		if (tc.Method == "HEAD" || w.Code == 304) && w.Body.Len() != 0 {
			t.Fatal(tc, w)
		}
		got = append(got, result{Status: w.Code, Calls: calls, Modified: w.Header().Get("Last-Modified"), Public: strings.HasPrefix(w.Header().Get("Cache-Control"), "public")})
	}
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	out := testcases.RailsFixture(t, []string{"actionpack", "activesupport", "actionview"}, bytes.NewReader(data), "testdata/conditional.rb")
	var want []result
	if err := json.Unmarshal(out, &want); err != nil || len(got) != len(want) {
		t.Fatalf("Action Pack %s: %v", out, err)
	}
	for i, v := range got {
		if v != want[i] {
			t.Errorf("%+v: Go %+v, Action Pack %+v", cases[i], v, want[i])
		}
	}
}

type publicCatalog struct{ web.Controller }

func (*publicCatalog) Filters() web.Filters[*publicCatalog] {
	return web.Filters[*publicCatalog]{{After: func(c *publicCatalog, _ context.Context) error {
		c.Header().Add("Set-Cookie", "session=secret")
		return nil
	}}}
}

func TestPublicCookies(t *testing.T) {
	c := validators{Version: []byte("v1"), Public: true}
	render := func(w io.Writer) error { _, err := io.WriteString(w, "catalog"); return err }
	actions := web.BindActions(publicCatalog{}, web.Methods[*publicCatalog]{Index: func(p *publicCatalog, _ context.Context) (web.Response, error) {
		return c.Render(p.Request, "text/plain", render), nil
	}})
	for _, tag := range []string{"", "*"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		actions.Index(w, r)
		if w.Code != 500 || w.Header().Get("Set-Cookie") != "" || w.Header().Get("ETag") != "" || w.Body.String() == "catalog" {
			t.Fatal(w)
		}
	}
	protected := web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := web.Send(r.Context(), w, c.Render(r, "text/plain", render)); err == nil {
			t.Fatal("allowed token-bearing public page")
		}
	}))
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	for range 2 {
		w := httptest.NewRecorder()
		protected.ServeHTTP(w, r)
		if w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w)
		}
		for _, cookie := range w.Result().Cookies() {
			r.AddCookie(cookie)
		}
	}
}

func TestConditionalDate(t *testing.T) {
	for _, stamp := range []time.Time{time.Unix(0, 0), time.Date(2025, 6, 1, 12, 0, 1, 123, time.FixedZone("offset", 3600))} {
		checkConditionalDate(t, stamp)
	}
}

func checkConditionalDate(t *testing.T, stamp time.Time) {
	t.Helper()
	date := stamp.UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		since  string
		status int
	}{{date, 304}, {stamp.Add(-time.Second).UTC().Format(http.TimeFormat), 200}, {"invalid", 200}} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Header.Set("If-Modified-Since", tc.since)
		w := httptest.NewRecorder()
		w.Header().Set("ETag", `"old"`)
		c := validators{LastModified: stamp}
		calls := 0
		err := web.Send(r.Context(), w, c.Render(r, "text/plain", func(w io.Writer) error { calls++; _, err := io.WriteString(w, "catalog"); return err }))
		h := w.Result().Header
		if err != nil || w.Code != tc.status || h.Get("ETag") != "" || h.Get("Last-Modified") != date || h.Get("Cache-Control") != "private, no-cache" || (calls == 0) != (tc.status == 304) {
			t.Fatal(tc, w, err)
		}
	}
}

func TestConditionalScope(t *testing.T) {
	c := validators{Public: true, Version: []byte("same revision")}
	render := func(w io.Writer) error { _, err := io.WriteString(w, "shared"); return err }
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	w := httptest.NewRecorder()
	w.Header()["set-cookie"] = []string{"id=7"}
	if err := web.Send(r.Context(), w, c.Render(r, "text/plain", render)); err == nil || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "" {
		t.Fatal(err, w)
	}
	w = httptest.NewRecorder()
	if err := web.Send(r.Context(), w, c.Render(r, "text/plain", render)); err != nil {
		t.Fatal(err)
	}
	tag := w.Header().Get("ETag")
	r.Header.Set("If-None-Match", tag)
	w = httptest.NewRecorder()
	c.Public = false
	if err := web.Send(r.Context(), w, c.Render(r, "text/plain", render)); err != nil || tag == "" || w.Code != 200 || w.Header().Get("ETag") == tag || w.Body.String() != "shared" {
		t.Fatal(err, w)
	}
}

func TestConditionalPrecedence(t *testing.T) {
	stamp := time.Date(2025, 6, 1, 12, 0, 1, 0, time.UTC)
	c := validators{Version: []byte("catalog v1"), LastModified: stamp, Public: true}
	check := func(method, tag string, since time.Time, status, calls int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, "/", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		r.Header.Set("If-Modified-Since", since.Format(http.TimeFormat))
		w := httptest.NewRecorder()
		rendered := 0
		err := web.Send(r.Context(), w, c.Render(r, "text/plain", func(out io.Writer) error {
			rendered++
			_, err := io.WriteString(out, "catalog")
			return err
		}))
		h := w.Result().Header
		if err != nil || w.Code != status || rendered != calls || h.Get("ETag") == "" || h.Get("Last-Modified") != stamp.Format(http.TimeFormat) || h.Get("Cache-Control") != "public, no-cache" {
			t.Fatal(method, tag, since, w, rendered, err)
		}
		if (method == "HEAD" || status == 304) && w.Body.Len() != 0 {
			t.Fatal(w.Body)
		}
		return h.Get("ETag")
	}
	old := stamp.Add(-time.Second)
	tag := check("GET", "", old, 200, 1)
	for _, method := range []string{"GET", "HEAD"} {
		if check(method, tag, old, 304, 0) != tag || check(method, `"other"`, stamp, 200, 1) != tag {
			t.Fatal("validator changed during revalidation")
		}
	}
}

func TestPublicCacheBytes(t *testing.T) {
	cache := web.PublicCache{MaxAge: time.Minute, StaleWhileRevalidate: 5 * time.Minute}
	data := []byte("catalog")
	get := func(media, tag, span string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		if span != "" {
			r.Header.Set("Range", span)
		}
		w := httptest.NewRecorder()
		if err := web.Send(r.Context(), w, cache.Bytes(r, media, data)); err != nil {
			t.Fatal(err)
		}
		return w
	}
	const media = "text/csv; charset=utf-8"
	w := get(media, "", "")
	tag := w.Header().Get("ETag")
	if w.Code != 200 || tag == "" || w.Header().Get("Content-Type") != media || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal(w)
	}
	if w := get(media, tag, ""); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "public, max-age=60, stale-while-revalidate=300" {
		t.Fatal(w)
	}
	if w := get(media, "", "bytes=1-3"); w.Code != 206 || w.Body.String() != "ata" || w.Header().Get("ETag") != tag {
		t.Fatal(w)
	}
	if w := get("", "", ""); w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w)
	}
}

func TestPublicCacheCompresses(t *testing.T) {
	t.Parallel()
	cache := web.PublicCache{MaxAge: time.Minute}
	long := []byte(strings.Repeat(`{"device":"phone"},`, 200))
	get := func(method, media string, data []byte, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, "/", http.NoBody)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		w.Header().Set("Vary", "Origin")
		if err := web.Send(r.Context(), w, cache.Bytes(r, media, data)); err != nil {
			t.Fatal(err)
		}
		return w
	}
	const accept = "Accept-Encoding"
	plain := get("GET", web.JSON, long)
	small := get("GET", web.JSON, long, accept, "gzip, br")
	if plain.Header().Get("Content-Encoding") != "" || !bytes.Equal(plain.Body.Bytes(), long) {
		t.Fatal(plain)
	}
	size := strconv.Itoa(small.Body.Len())
	if h := small.Header(); small.Code != 200 || h.Get("Content-Encoding") != "gzip" || h.Get("Content-Length") != size || h.Get("Content-Type") != web.JSON || small.Body.Len() >= len(long)/5 {
		t.Fatal(small.Code, h)
	}
	unpacked, err := gzip.NewReader(small.Body)
	if err != nil {
		t.Fatal(err)
	}
	if body, readErr := io.ReadAll(unpacked); readErr != nil || !bytes.Equal(body, long) {
		t.Fatal(readErr, len(body))
	}
	tag := small.Header().Get("ETag")
	if tag == "" || tag == plain.Header().Get("ETag") {
		t.Error("the two bodies share a tag", tag)
	}
	for _, w := range []*httptest.ResponseRecorder{plain, small, get("GET", web.JSON, long, accept, "gzip", "If-None-Match", tag)} {
		if got := w.Header().Values("Vary"); !slices.Equal(got, []string{"Origin", accept}) {
			t.Error("Vary", got)
		}
	}
	if w := get("GET", web.JSON, long, accept, "gzip", "If-None-Match", tag); w.Code != 304 || w.Header().Get("ETag") != tag || w.Header().Get("Content-Encoding") != "" || w.Body.Len() != 0 {
		t.Error("not modified", w.Code, w.Header())
	}
	if w := get("GET", web.JSON, long, "If-None-Match", tag); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), long) {
		t.Error("another encoding's tag", w.Code)
	}
	if w := get("HEAD", web.JSON, long, accept, "gzip"); w.Header().Get("Content-Length") != size || w.Body.Len() != 0 {
		t.Error("HEAD", w.Header())
	}
	if w := get("GET", web.JSON, long, accept, "gzip", "Range", "bytes=1-3"); w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" {
		t.Error("range of a compressed body", w.Code)
	}
	if w := get("GET", web.JSON, long, "Range", "bytes=1-8"); w.Code != 206 || w.Body.String() != `"device"` {
		t.Error("range of a plain body", w.Code)
	}
	for _, media := range []string{"text/csv", "application/feed+json; charset=utf-8", "application/atom+xml", "application/xml"} {
		if w := get("GET", media, long, accept, "gzip"); w.Header().Get("Content-Encoding") != "gzip" {
			t.Error(media, "sent as it is")
		}
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"short": get("GET", web.JSON, long[:1000], accept, "gzip"), "picture": get("GET", "image/png", long, accept, "gzip"),
		"refused": get("GET", web.JSON, long, accept, "gzip;q=0"), "nothing accepted": get("GET", web.JSON, long, accept, "identity;q=0"),
	} {
		if w.Code != 200 || w.Header().Get("Content-Encoding") != "" {
			t.Error(name, w.Code, w.Header())
		}
	}
}

func BenchmarkPublicCacheGzip(b *testing.B) {
	data := []byte(strings.Repeat(`{"device":"phone","width":71.5,"height":146.7},`, 180<<10/48))
	r := httptest.NewRequestWithContext(b.Context(), "GET", "/", http.NoBody)
	r.Header.Set("Accept-Encoding", "gzip")
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if err := web.Send(r.Context(), httptest.NewRecorder(), web.PublicCache{MaxAge: time.Minute}.Bytes(r, web.JSON, data)); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPublicCache(t *testing.T) {
	data := []byte("catalog")
	cache := web.PublicCache{MaxAge: 5 * time.Minute}
	file := func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "catalog.txt", time.Time{}, bytes.NewReader(data))
	}
	serve := func(tag string, status int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		if err := web.Send(r.Context(), w, cache.Serve(r, data, file)); err != nil {
			t.Fatal(err)
		}
		if w.Code != status || w.Header().Get("Cache-Control") != "public, max-age=300" || w.Header().Get("ETag") == "" || (status == 304 && w.Body.Len() != 0) || (status == 200 && !bytes.Equal(w.Body.Bytes(), data)) {
			t.Fatal(w)
		}
		return w.Header().Get("ETag")
	}
	tag := serve("", 200)
	serve(tag, 304)
	data = []byte("revised")
	if serve(tag, 200) == tag {
		t.Fatal("reused validator across revisions")
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	for _, p := range []web.PublicCache{{}, {MaxAge: time.Nanosecond}, {MaxAge: time.Minute, StaleWhileRevalidate: -time.Second}, {MaxAge: time.Minute, StaleWhileRevalidate: time.Millisecond}} {
		if err := web.Send(r.Context(), httptest.NewRecorder(), p.Serve(r, data, file)); err == nil {
			t.Fatal("accepted", p)
		}
	}
	cookie := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "a=b")
		file(w, r)
	}
	for _, handler := range []http.HandlerFunc{nil, cookie} {
		w := httptest.NewRecorder()
		if err := web.Send(r.Context(), w, cache.Serve(r, data, handler)); err == nil || w.Body.Len() != 0 || len(w.Header()) != 0 {
			t.Fatal(err, w)
		}
	}
}
