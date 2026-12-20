package publichttp

import (
	"net/netip"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func FuzzAddressRoundTrip(f *testing.F) {
	for _, s := range []string{"8.8.8.8", "10.0.1.1", "::1", "2001:db8::1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			return
		}
		if (ip.IsPrivate() || ip.IsLoopback() || !ip.IsGlobalUnicast() || ip.Zone() != "") && public(ip) {
			t.Fatal(ip)
		}
		if ip.Is4() {
			raw := [16]byte{0, 0x64, 0xff, 0x9b}
			v4 := ip.As4()
			copy(raw[12:], v4[:])
			if public(netip.AddrFrom16(raw)) != public(ip) {
				t.Fatal(ip)
			}
		}
		canonical, err := netip.ParseAddr(ip.String())
		testcases.RoundTrip(t, ip, canonical, err)
		if public(ip) != public(canonical) {
			t.Fatal(ip, err)
		}
	})
}
