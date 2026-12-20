package webpush

import (
	"testing"
)

func FuzzEndpointRoundTrip(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		u, err := parseEndpoint(s)
		if err != nil {
			return
		}
		v, err := parseEndpoint(u.String())
		if err != nil || u.Host != v.Host || u.RequestURI() != v.RequestURI() {
			t.Fatal("endpoint changed on serialization")
		}
	})
}
