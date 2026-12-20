package webpush

import (
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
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
		if err != nil {
			t.Fatal(err)
		}
		testcases.RoundTrip(t, [2]string{u.Host, u.RequestURI()}, [2]string{v.Host, v.RequestURI()}, err)
	})
}
