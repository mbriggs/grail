package web

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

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

// Rails may mark messages for discard in a serialized flash value.
func (s *FlashStore[T]) load(r *http.Request) map[string]T {
	value, _ := s.cookie.Get(r)
	for _, key := range value.Discard {
		delete(value.Flashes, key)
	}
	return value.Flashes
}

func (s *FlashStore[T]) save(w HeaderWriter, r *http.Request, path string, value T) error {
	message := flashValue[T]{Discard: []string{}, Flashes: map[string]T{path: value}}
	return s.cookie.Set(w, r, message, time.Now().Add(s.ttl))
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
		if err := s.save(w, r, path, value); err != nil {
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
	value, ok := s.load(r)[path]
	if ok {
		s.cookie.Delete(w, r)
	}
	return value, ok
}
