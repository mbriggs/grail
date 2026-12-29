package forwarded

import (
	"net/http"
	"net/netip"
	"testing"
)

func TestNetwork(t *testing.T) {
	for peer, want := range map[string]string{
		"192.0.2.1:80":              "192.0.2.1",
		"[::ffff:192.0.2.1]:80":     "192.0.2.1",
		"[2001:db8:1:2:3:4:5:6]:80": "2001:db8:1:2::/64",
		"[2001:db8:1:2::9]:80":      "2001:db8:1:2::/64",
		"[2001:db8:1:3::9]:80":      "2001:db8:1:3::/64",
		"[fe80::1%en0]:80":          "fe80::/64",
		"@":                         "",
		"":                          "",
	} {
		r := &http.Request{RemoteAddr: peer}
		if got := Network(r); got != want {
			t.Errorf("%q: %q, want %q", peer, got, want)
		}
		// What a trusted proxy says goes before the proxy's own address.
		for _, said := range []string{"198.51.100.7", "::ffff:198.51.100.7"} {
			if got := Network(With(r, netip.MustParseAddr(said), true)); got != "198.51.100.7" {
				t.Errorf("behind %q: %q", peer, got)
			}
		}
	}
}
