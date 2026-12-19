package web

import (
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"
)

// FlashMessages holds one request's messages. Its zero value is empty.
// Keys such as "notice" and "alert" are application conventions.
type FlashMessages[T any] struct {
	current map[string]T
	next    map[string]T
}

func (f *FlashMessages[T]) Get(key string) (T, bool) {
	v, ok := f.current[key]
	return v, ok
}

// All returns a shallow copy of the messages visible now.
func (f *FlashMessages[T]) All() map[string]T { return maps.Clone(f.current) }

// Set makes a message visible now and on the following request.
func (f *FlashMessages[T]) Set(key string, value T) {
	f.Now(key, value)
	f.Keep(key)
}

// Now replaces a message for this request only.
func (f *FlashMessages[T]) Now(key string, value T) {
	if f.current == nil {
		f.current = make(map[string]T)
	}
	f.current[key] = value
	delete(f.next, key)
}

// Keep carries the selected messages forward, or all messages with no arguments.
func (f *FlashMessages[T]) Keep(keys ...string) {
	if len(keys) == 0 {
		f.next = maps.Clone(f.current)
		return
	}
	for _, key := range keys {
		if v, ok := f.Get(key); ok {
			if f.next == nil {
				f.next = make(map[string]T)
			}
			f.next[key] = v
		}
	}
}

// Discard removes messages from the next request while leaving them visible now.
// With no arguments it applies to all messages.
func (f *FlashMessages[T]) Discard(keys ...string) {
	if len(keys) == 0 {
		clear(f.next)
	}
	for _, key := range keys {
		delete(f.next, key)
	}
}

func (f *FlashMessages[T]) Delete(key string) {
	delete(f.current, key)
	delete(f.next, key)
}

func (f *FlashMessages[T]) Clear() { clear(f.current); clear(f.next) }

func (f *FlashMessages[T]) Update(values map[string]T) {
	for k, v := range values {
		f.Set(k, v)
	}
}

func (f *FlashMessages[T]) Replace(values map[string]T) {
	f.Clear()
	f.Update(values)
}

// flashValue follows ActionDispatch::Flash::FlashHash#to_session_value.
type flashValue[T any] struct {
	Discard []string     `json:"discard"`
	Flashes map[string]T `json:"flashes"`
}

// FlashStore keeps the Rails flash value in a dedicated encrypted cookie.
type FlashStore[T any] struct {
	cookie *EncryptedCookie[flashValue[T]]
	ttl    time.Duration
}

func NewFlashStore[T any](name string, ttl time.Duration, keys ...[]byte) (*FlashStore[T], error) {
	if ttl <= 0 {
		return nil, errors.New("web: flash lifetime must be positive")
	}
	cookie, err := NewEncryptedCookie[flashValue[T]](name, keys...)
	if err != nil {
		return nil, err
	}
	return &FlashStore[T]{cookie, ttl}, nil
}

// Load reads the messages once for a handler. Incoming entries expire on
// commit unless the handler calls Keep or assigns them again.
func (s *FlashStore[T]) Load(r *http.Request) *FlashMessages[T] {
	value, _ := s.cookie.Get(r)
	for _, key := range value.Discard {
		delete(value.Flashes, key)
	}
	return &FlashMessages[T]{current: value.Flashes}
}

// Commit writes the next request's messages or expires a presented cookie.
// Call once before writing headers, including when rendering a flash.
func (s *FlashStore[T]) Commit(w HeaderWriter, r *http.Request, f *FlashMessages[T]) error {
	if len(f.next) == 0 {
		if _, err := r.Cookie(HostCookieName(r, s.cookie.name)); err == nil {
			s.cookie.Delete(w, r)
		}
		return nil
	}
	return s.cookie.Set(w, r, flashValue[T]{Discard: []string{}, Flashes: f.next}, time.Now().Add(s.ttl))
}

// Redirect sends a local redirect with one message for the destination.
// Status zero uses Redirect's method defaults. Only the escaped path goes
// into the cookie, even if target includes a query or fragment.
func (s *FlashStore[T]) Redirect(r *http.Request, target string, status int, value T) Response {
	return func(w http.ResponseWriter) error {
		code, err := redirectStatus(r, target, status)
		if err != nil {
			return err
		}
		path := target
		if i := strings.IndexAny(path, "?#"); i >= 0 {
			path = path[:i]
		}
		if err := s.Commit(w, r, &FlashMessages[T]{next: map[string]T{path: value}}); err != nil {
			return err
		}
		writeRedirect(w, target, code)
		return nil
	}
}

// Take reads a redirect message on a matching GET and stages deletion of
// the whole cookie. Other requests leave the cookie untouched.
func (s *FlashStore[T]) Take(w HeaderWriter, r *http.Request) (T, bool) {
	return s.TakeFor(w, r, r.URL.EscapedPath())
}

// TakeFor is Take for a redirect chain. Pass the original escaped path
// when the final page differs from the original destination.
func (s *FlashStore[T]) TakeFor(w HeaderWriter, r *http.Request, path string) (T, bool) {
	if r.Method != http.MethodGet {
		var zero T
		return zero, false
	}
	value, ok := s.Load(r).Get(path)
	if ok {
		s.cookie.Delete(w, r)
	}
	return value, ok
}
