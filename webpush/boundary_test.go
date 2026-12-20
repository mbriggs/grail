package webpush

import (
	"testing"
)

func FuzzEndpointRoundTrip(f *testing.F) {
	f.Add("https://push.example.org/q?value=a%2Fb")
	f.Add("http://push.example.org/")
	f.Fuzz(func(t *testing.T, s string) {
		u, err := parseEndpoint(s)
		if err != nil {
			return
		}
		if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			t.Fatal("invalid endpoint accepted")
		}
		v, err := parseEndpoint(u.String())
		if err != nil || u.Host != v.Host || u.RequestURI() != v.RequestURI() {
			t.Fatal("endpoint changed on serialization")
		}
	})
}
