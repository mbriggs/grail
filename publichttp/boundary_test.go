package publichttp

import (
	"net/netip"
	"testing"
)

func FuzzAddressRoundTrip(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			return
		}
		canonical, err := netip.ParseAddr(ip.String())
		if err != nil || public(ip) != public(canonical) {
			t.Fatal(ip, err)
		}
	})
}
